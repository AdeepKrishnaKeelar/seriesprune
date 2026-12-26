package recommend

import (
	"math"
	"strings"
	"testing"
)

func priced() Report {
	return Report{
		Total:       Size{Metrics: 5, Series: 20000},
		DropMetrics: []MetricDrop{{Name: "a", Metrics: []string{"a"}, Series: 12000}, {Name: "b", Metrics: []string{"b"}, Series: 500}},
		DropLabels:  []LabelDrop{{Name: "c", Metrics: []string{"c"}, Labels: []string{"id"}, Before: 600, After: 200}},
		RemoveRules: []Metric{{Name: "job:d:sum", Series: 100}},
	}
}

func TestPrice(t *testing.T) {
	report := priced()
	if err := report.SetPrice(6.5, "USD"); err != nil {
		t.Fatal(err)
	}
	if report.Price.Saved != 84.5 { // 13,000 series
		t.Errorf("saved %v, want 84.5", report.Price.Saved)
	}
	var out strings.Builder
	if err := report.Markdown(&out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"| Recommendation | Count | Series saved | Saved per month |\n",
		"| Drop metrics that nothing uses | 2 | 12500 (62.5%) | 81.25 USD |\n",
		"| Remove labels that no query needs | 1 | 400 (2.0%) | 2.60 USD |\n",
		"| **Together** | | **13000 (65.0%)** | **84.50 USD** |\n",
		"6.50 USD per 1,000 active series",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the report is missing %q:\n%s", want, out.String())
		}
	}

	if err := report.SetPrice(13, "€"); err != nil {
		t.Fatal(err)
	}
	if got := report.Price.money(report.Price.Saved); got != "169 €" {
		t.Errorf("money() = %q", got)
	}
}

func TestPriceErrors(t *testing.T) {
	for _, price := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		if report := priced(); report.SetPrice(price, "USD") == nil {
			t.Errorf("price %v is accepted", price)
		}
	}
	for _, currency := range []string{"", "a|b", "a\nb"} {
		if report := priced(); report.SetPrice(1, currency) == nil {
			t.Errorf("currency %q is accepted", currency)
		}
	}
}
