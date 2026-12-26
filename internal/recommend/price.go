package recommend

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

// Price is what the series cost. Everybody pays differently, so the user gives
// the price; seriesprune knows none.
type Price struct {
	PerThousand float64 `json:"per_1000_series"` // per month
	Currency    string  `json:"currency"`
	Saved       float64 `json:"saved_per_month"` // by all recommendations together
}

// SetPrice adds the price of 1,000 active series per month to the report, and
// works out what the recommendations save.
func (r *Report) SetPrice(perThousand float64, currency string) error {
	if !(perThousand > 0) || math.IsInf(perThousand, 0) { // also false for "not a number"
		return errors.New("the price must be more than 0")
	}
	if currency == "" || strings.ContainsAny(currency, "|\n") {
		return errors.New("the currency must be a short text such as USD or €")
	}
	metrics, labels, rules := r.saved()
	r.Price = &Price{PerThousand: perThousand, Currency: currency}
	r.Price.Saved = math.Round(r.Price.of(metrics+labels+rules)*100) / 100
	return nil
}

// of returns what a number of series costs per month.
func (p *Price) of(series int) float64 { return float64(series) / 1000 * p.PerThousand }

// money writes an amount. Cents only matter for small ones.
func (p *Price) money(amount float64) string {
	if amount >= 100 {
		return fmt.Sprintf("%.0f %s", amount, p.Currency)
	}
	return fmt.Sprintf("%.2f %s", amount, p.Currency)
}

// saved returns the number of series that each kind of recommendation saves.
func (r *Report) saved() (metrics, labels, rules int) {
	for _, d := range r.DropMetrics {
		metrics += d.Series
	}
	for _, d := range r.DropLabels {
		labels += d.Saved()
	}
	return metrics, labels, sum(r.RemoveRules)
}
