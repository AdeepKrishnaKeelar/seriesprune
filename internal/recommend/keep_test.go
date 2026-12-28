package recommend

import (
	"slices"
	"strings"
	"testing"
)

func TestKeep(t *testing.T) {
	// Everything that the report recommends or announces, by name.
	recommended := func(r Report) []string {
		var names []string
		for _, d := range r.DropMetrics {
			names = append(names, d.Metrics...)
		}
		for _, list := range [][]LabelDrop{r.DropLabels, r.ReviewLabels, r.Aggregate} {
			for _, d := range list {
				names = append(names, "labels of "+d.Name)
			}
		}
		for _, list := range [][]Metric{r.RemoveRules, r.AfterRules} {
			for _, m := range list {
				names = append(names, m.Name)
			}
		}
		slices.Sort(names)
		return slices.Compact(names)
	}
	build := func(patterns ...string) Report {
		t.Helper()
		in, f := example(t)
		keep, err := ParseKeep(patterns)
		if err != nil {
			t.Fatal(err)
		}
		in.Keep = keep
		report, err := Build(t.Context(), in, f)
		if err != nil {
			t.Fatal(err)
		}
		return report
	}
	before := recommended(build())

	tests := []struct {
		name     string
		patterns []string
		gone     []string // no longer recommended
		kept     []string // listed as kept on request
	}{
		{"unused metric", []string{"unused_total"}, []string{"unused_total"}, []string{"unused_total"}},
		{"pattern", []string{"unused_.*"}, []string{"unused_total"}, []string{"unused_total"}},
		{"must fit the whole name", []string{"unused"}, nil, nil},
		{"labels of a used metric", []string{"requests_total"}, []string{"labels of requests_total"}, nil},
		{"part of a histogram", []string{"size_bytes_sum"}, []string{"size_bytes_sum"}, []string{"size_bytes_sum"}},
		{"whole histogram", []string{"size_bytes"}, []string{"size_bytes_bucket", "size_bytes_sum"}, []string{"size_bytes_bucket", "size_bytes_sum"}},
		{"recorded metric, and what its rule reads", []string{"rule:unused"},
			[]string{"only_for_rules_total", "rule:only_for_unused", "rule:unused"}, []string{"rule:unused"}},
		{"metric that only useless rules read", []string{"only_for_rules_total"},
			[]string{"labels of only_for_rules_total", "only_for_rules_total"}, nil},
		{"two", []string{"unused_total", "requests_total"}, []string{"labels of requests_total", "unused_total"}, []string{"unused_total"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := build(tt.patterns...)
			want := slices.DeleteFunc(slices.Clone(before), func(name string) bool { return slices.Contains(tt.gone, name) })
			for _, name := range tt.gone {
				if !slices.Contains(before, name) {
					t.Errorf("%s was not recommended before, so this tests nothing", name)
				}
			}
			if got := recommended(report); !slices.Equal(got, want) {
				t.Errorf("recommended:\n%q\nwant:\n%q", got, want)
			}
			var kept []string
			for _, m := range report.Kept {
				if m.Reason == asked {
					kept = append(kept, m.Name)
				}
			}
			slices.Sort(kept)
			if !slices.Equal(kept, tt.kept) {
				t.Errorf("kept %q, want %q", kept, tt.kept)
			}
			warned := strings.Contains(strings.Join(report.Warnings, "\n"), "fits none of the metrics")
			if warned != (tt.gone == nil) {
				t.Errorf("warnings: %q", report.Warnings)
			}
		})
	}

	// The generated config looks at StillUsed. If a kept part were missing
	// there, the collector would drop the whole histogram.
	for _, d := range build("size_bytes_sum").DropMetrics {
		if d.Name == "size_bytes" && !slices.Contains(d.StillUsed, "size_bytes_sum") {
			t.Errorf("size_bytes_sum is kept, but not in StillUsed: %+v", d)
		}
	}
}

func TestParseKeepError(t *testing.T) {
	if _, err := ParseKeep([]string{"ok", "a("}); err == nil || !strings.Contains(err.Error(), `"a("`) {
		t.Errorf("error = %v, want it to name the pattern", err)
	}
}
