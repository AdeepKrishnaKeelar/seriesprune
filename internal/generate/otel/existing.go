package otel

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/djordjelakicevic/seriesprune/internal/recommend"
)

// Names returns the names of all processors that this package makes.
func Names() []string { return []string{filterName, transformName, histogramsName} }

// Update returns processors for a config that may have some of an earlier run.
// existing are the settings of its processors, by name. What the earlier run
// removes stays removed: those metrics are no longer in Mimir, so the new report
// doesn't know about them. Without this, they would come back.
func Update(r recommend.Report, existing map[string]any) (names []string, settings string, skipped Skipped, err error) {
	p, skipped := newPlan(r)
	old, err := readPlan(existing)
	if err != nil {
		return nil, "", skipped, err
	}
	p.merge(old)
	if p.empty() {
		return nil, "", skipped, nil
	}
	return p.names(), p.header(r.Time) + p.processors(0), skipped, nil
}

// merge adds what another plan removes.
func (p *plan) merge(old plan) {
	maps.Copy(p.drop, old.drop)
	for name := range old.keepCount {
		if _, ok := p.keepCount[name]; !ok {
			p.keepCount[name], p.keepSum[name] = old.keepCount[name], old.keepSum[name]
		}
	}
	for name, labels := range old.addUp {
		p.addLabels(name, labels)
	}

	// The two can be about the same histogram: first only the count was left of
	// it, and now nobody uses that either.
	for name := range maps.Clone(p.keepCount) {
		p.keepCount[name] = p.keepCount[name] && !p.drop[name+"_count"]
		p.keepSum[name] = p.keepSum[name] && !p.drop[name+"_sum"]
		if p.drop[name] || !p.keepCount[name] && !p.keepSum[name] {
			p.drop[name] = true
			delete(p.keepCount, name)
			delete(p.keepSum, name)
			continue
		}
		// Labels are removed after the count is taken out, so from the count.
		if labels, ok := p.addUp[name]; ok {
			if p.keepCount[name] {
				p.addLabels(name+"_count", labels)
			}
			if p.keepSum[name] {
				p.addLabels(name+"_sum", labels)
			}
			delete(p.addUp, name)
		}
	}
	for name := range p.drop {
		delete(p.addUp, name)
	}
}

func (p *plan) addLabels(name string, labels set) {
	if p.addUp[name] == nil {
		p.addUp[name] = set{}
	}
	maps.Copy(p.addUp[name], labels)
}

var (
	listPattern   = regexp.MustCompile(`^(.*)ContainsValue\(\[([\s\S]*)\], metric\.name\)$`)
	stringPattern = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
	deletePattern = regexp.MustCompile(`^delete_key\(datapoint\.attributes, ("(?:[^"\\]|\\.)*")\) where metric\.name == ("(?:[^"\\]|\\.)*")$`)
)

// readPlan reads the plan back from processors that this package made. If
// somebody added something else to them it fails, because that would be lost.
func readPlan(existing map[string]any) (plan, error) {
	p := plan{drop: set{}, keepCount: set{}, keepSum: set{}, addUp: map[string]set{}}
	for _, name := range Names() {
		for _, text := range expressions(existing[name]) {
			if !p.read(name, strings.TrimSpace(text)) {
				return p, fmt.Errorf("%s has something that seriesprune didn't write: %s. Move it to a processor of its own", name, oneLine(text))
			}
		}
	}
	// Both have the same names, with false for the part that isn't kept.
	for name := range p.keepSum {
		if !p.keepCount[name] {
			p.keepCount[name] = false
		}
	}
	for name := range p.keepCount {
		if !p.keepSum[name] {
			p.keepSum[name] = false
		}
	}
	return p, nil
}

// read reads one expression. It returns false if it doesn't know it.
func (p plan) read(processor, text string) bool {
	if m := deletePattern.FindStringSubmatch(text); m != nil {
		label, okLabel := unquote(m[1])
		name, okName := unquote(m[2])
		if okLabel && okName {
			p.addLabels(name, set{label: true})
		}
		return okLabel && okName
	}
	m := listPattern.FindStringSubmatch(text)
	if m == nil {
		// These are always the same, and written again.
		return strings.HasPrefix(text, "metric.type == METRIC_DATA_TYPE_") ||
			strings.HasPrefix(text, `set(datapoint.cache["now"], `) ||
			text == `set(datapoint.time_unix_nano, datapoint.cache["now"])` ||
			text == `aggregate_on_attributes("sum")`
	}
	names := set{}
	for _, quoted := range stringPattern.FindAllString(m[2], -1) {
		name, ok := unquote(quoted)
		if !ok {
			return false
		}
		names[name] = true
	}
	switch before := m[1]; {
	case processor == filterName && before == "":
		maps.Copy(p.drop, names)
	case before == "extract_count_metric(false) where ":
		maps.Copy(p.keepCount, names)
	case before == "extract_sum_metric(false) where ":
		maps.Copy(p.keepSum, names)
	default:
		// The other lists repeat names that are read elsewhere.
		return before == "" || before == "datapoint.flags == FLAG_NO_RECORDED_VALUE and "
	}
	return true
}

// expressions returns all texts in the settings, except simple options.
func expressions(settings any) []string {
	var result []string
	switch v := settings.(type) {
	case string:
		return []string{v}
	case []any:
		for _, item := range v {
			result = append(result, expressions(item)...)
		}
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(v)) {
			if key != "error_mode" && key != "shared_cache" {
				result = append(result, expressions(v[key])...)
			}
		}
	}
	return result
}

// unquote is the opposite of quote.
func unquote(text string) (string, bool) {
	name, err := strconv.Unquote(strings.ReplaceAll(text, "$$", "$"))
	return name, err == nil
}
