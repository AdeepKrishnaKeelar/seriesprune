package promql

import "testing"

func TestAsksToBeIgnored(t *testing.T) {
	tests := []struct {
		query string
		want  bool
	}{
		{`count by (job) (up{__ignore_usage__=""})`, true}, // mimirtool analyze
		{`sum(rate(x{a="b",__ignore_usage__=""}[5m]))`, true},
		{`x{__ignore_usage__=""} / y{__ignore_usage__=""}`, true},

		{`up`, false},
		{`x{__ignore_usage__=""} / y`, false}, // y is used
		{`x{a="__ignore_usage__"}`, false},    // a value, not a label
		{`sum by (__ignore_usage__) (x)`, false},
		{`1 + 1`, false},
		{`sum(x{__ignore_usage__=""}`, false}, // broken: treat it like other broken queries
	}
	for _, tt := range tests {
		if got := AsksToBeIgnored(tt.query); got != tt.want {
			t.Errorf("AsksToBeIgnored(%s) = %v, want %v", tt.query, got, tt.want)
		}
	}
}
