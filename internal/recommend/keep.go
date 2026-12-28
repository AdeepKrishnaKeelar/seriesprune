package recommend

import (
	"fmt"
	"regexp"
	"slices"
)

// Keep says which metrics must stay as they are, although nothing seems to use
// them. An example are the metrics of a job that runs once a year.
type Keep []keepPattern

type keepPattern struct {
	text string // what the user wrote
	name *regexp.Regexp
}

// ParseKeep reads names of metrics. As in PromQL, each can be a regular
// expression, and has to fit the whole name: billing_.* or billing_runs_total.
func ParseKeep(patterns []string) (Keep, error) {
	var keep Keep
	for _, text := range patterns {
		name, err := regexp.Compile("^(?:" + text + ")$")
		if err != nil {
			return nil, fmt.Errorf("%q is not a valid regular expression: %w", text, err)
		}
		keep = append(keep, keepPattern{text, name})
	}
	return keep, nil
}

// has reports whether one of the names must be kept.
func (k Keep) has(names ...string) bool {
	return slices.ContainsFunc(k, func(p keepPattern) bool { return slices.ContainsFunc(names, p.name.MatchString) })
}

// keeps reports whether a metric of the family must be kept. The report calls
// histograms by their name without _bucket, so that name works too, and means
// all parts.
func (in Input) keeps(f family, metric string) bool { return in.Keep.has(f.name, metric) }

// warnKeep warns about patterns that fit nothing. It may be a typing error, but
// also a metric that isn't there at the moment.
func (r *Report) warnKeep(in Input, families []family) {
	for _, p := range in.Keep {
		fits := slices.ContainsFunc(families, func(f family) bool { return p.name.MatchString(f.name) })
		for name := range in.Series {
			fits = fits || p.name.MatchString(name)
		}
		if !fits {
			r.Warnings = append(r.Warnings, fmt.Sprintf("--keep %q fits none of the metrics that %s has at the moment. Is it spelled correctly?", p.text, in.Server))
		}
	}
}
