package otel

import (
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/djordjelakicevic/seriesprune/internal/recommend"
)

func settings(t *testing.T, text string) map[string]any {
	t.Helper()
	var result map[string]any
	if err := yaml.Unmarshal([]byte(text), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

// What is written must be read back as the same plan, also with odd names.
func TestReadPlan(t *testing.T) {
	want := plan{
		drop:      set{"a": true, `odd "$name"\]`: true},
		keepCount: set{"h": true, "s": true, "u": false},
		keepSum:   set{"h": false, "s": true, "u": true},
		addUp:     map[string]set{"b": {"id": true, "a b$": true}, "h_count": {"id": true}},
	}
	got, err := readPlan(settings(t, want.processors(0)))
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v\nwant %+v", got, err, want)
	}
}

func TestReadPlanRefusesOtherExpressions(t *testing.T) {
	_, err := readPlan(settings(t, `{filter/seriesprune: {metric_conditions: ['metric.name == "mine"']}}`))
	if err == nil || !strings.Contains(err.Error(), "Move it to a processor of its own") {
		t.Errorf("got %v", err)
	}
}

// After the first run, Mimir no longer has the removed metrics and labels.
// The second report only has what is new since then.
func TestUpdateKeepsEarlierRemovals(t *testing.T) {
	first := plan{
		drop:      set{"old": true, "h_bucket": true, "h_sum": true},
		keepCount: set{"h": true, "gone": true},
		keepSum:   set{"h": false, "gone": false},
		addUp:     map[string]set{"requests": {"id": true}, "h_count": {"id": true}, "later_unused": {"id": true}},
	}
	_, got, _, err := Update(recommend.Report{
		Time: "2026-02-03",
		DropMetrics: []recommend.MetricDrop{
			{Name: "new", Metrics: []string{"new"}},
			{Name: "gone_count", Metrics: []string{"gone_count"}},
			{Name: "later_unused", Metrics: []string{"later_unused"}},
		},
		DropLabels: []recommend.LabelDrop{
			{Name: "requests", Type: "counter", Metrics: []string{"requests"}, Labels: []string{"path"}},
		},
	}, settings(t, first.processors(0)))
	if err != nil {
		t.Fatal(err)
	}
	p, err := readPlan(settings(t, got))
	if err != nil {
		t.Fatal(err)
	}
	want := plan{
		drop:      set{"old": true, "h_bucket": true, "h_sum": true, "new": true, "gone": true, "gone_count": true, "later_unused": true},
		keepCount: set{"h": true},
		keepSum:   set{"h": false},
		addUp:     map[string]set{"requests": {"id": true, "path": true}, "h_count": {"id": true}},
	}
	if !reflect.DeepEqual(p, want) {
		t.Errorf("got  %+v\nwant %+v", p, want)
	}
}
