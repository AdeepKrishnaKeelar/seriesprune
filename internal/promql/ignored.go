package promql

import (
	"slices"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"
)

// ignoreMark is the name of a label that no metric has. Tools that only look
// at metrics add it to their queries, to say "this is not use". One of them is
// "mimirtool analyze", which counts the series of every single metric with
//
//	count by (job) (http_requests_total{__ignore_usage__=""})
const ignoreMark = "__ignore_usage__"

// AsksToBeIgnored reports whether a query says itself that it is not use. All
// its selectors must say so: if only some do, the query counts as usual.
func AsksToBeIgnored(query string) bool {
	expr, err := parse(query, func(string) bool { return true })
	if err != nil {
		return false
	}
	marked, others := 0, 0
	// The visitor never returns an error, so Inspect has none to report.
	parser.Inspect(expr, func(node parser.Node, _ []parser.Node) error {
		if s, ok := node.(*parser.VectorSelector); ok {
			if slices.ContainsFunc(s.LabelMatchers, func(m *labels.Matcher) bool { return m.Name == ignoreMark }) {
				marked++
			} else {
				others++
			}
		}
		return nil
	})
	return marked > 0 && others == 0
}
