// Package promapi asks Mimir, Prometheus or Thanos about metrics through the standard
// Prometheus query API: what their labels and types are, and how many series they have.
package promapi

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/djordjelakicevic/seriesprune/internal/source/httpapi"
)

// Client reads from one Prometheus, one Thanos, or one Mimir tenant.
type Client struct {
	api *httpapi.Client

	// now is the time all questions are about. It stays the same for the whole
	// run, so that numbers can be compared with each other.
	now time.Time
}

// New returns a client for a Prometheus, or for something with the same API: a
// Thanos, or Mimir at an address such as http://mimir:8080/prometheus.
func New(api *httpapi.Client) *Client { return &Client{api: api, now: time.Now()} }

// IsMimir says whether the server is a Mimir.
func (c *Client) IsMimir(ctx context.Context) (bool, error) {
	var response struct {
		Data struct {
			Application string `json:"application"` // Prometheus doesn't have it
		} `json:"data"`
	}
	err := c.api.GetJSON(ctx, "api/v1/status/buildinfo", nil, &response)
	return strings.Contains(response.Data.Application, "Mimir"), err
}

// Stores are the servers that a Thanos gets its data from.
type Stores struct {
	Rulers int // how many of them are a Thanos Ruler
	Others int // sidecars, store gateways, ...
	Down   int // how many of all these don't answer

	// ExternalLabels are the names of the labels that Thanos knows from the
	// config of these servers. They are not on the metrics when these are scraped.
	ExternalLabels []string
}

// Stores asks a Thanos for its servers. Only Thanos has this API, so any other
// server answers with an error.
//
// A server that is down is only in this list for a while. After that, nothing
// tells that it is missing.
func (c *Client) Stores(ctx context.Context) (Stores, error) {
	var response struct {
		Data map[string][]struct { // by type, such as "sidecar" or "rule"
			LastError any                 `json:"lastError"` // null if there is none
			LabelSets []map[string]string `json:"labelSets"`
		} `json:"data"`
	}
	if err := c.api.GetJSON(ctx, "api/v1/stores", nil, &response); err != nil {
		return Stores{}, err
	}
	var result Stores
	labels := map[string]bool{}
	for kind, servers := range response.Data {
		if kind == "rule" {
			result.Rulers += len(servers)
		} else {
			result.Others += len(servers)
		}
		for _, server := range servers {
			if server.LastError != nil {
				result.Down++
			}
			for _, set := range server.LabelSets {
				for name := range set {
					labels[name] = true
				}
			}
		}
	}
	result.ExternalLabels = slices.Sorted(maps.Keys(labels))
	return result, nil
}

// SendsCopies says whether a Prometheus sends its metrics to another system,
// through remote_write.
func (c *Client) SendsCopies(ctx context.Context) (bool, error) {
	var response struct {
		Data struct {
			YAML string `json:"yaml"`
		} `json:"data"`
	}
	if err := c.api.GetJSON(ctx, "api/v1/status/config", nil, &response); err != nil {
		return false, err
	}
	var config struct {
		RemoteWrite []struct{} `yaml:"remote_write"`
	}
	if err := yaml.Unmarshal([]byte(response.Data.YAML), &config); err != nil {
		return false, errors.New("the answer is not the expected YAML") // the YAML error could quote the config
	}
	return len(config.RemoteWrite) > 0, nil
}

// IsReadByOthers says whether other systems, such as Thanos or another
// Prometheus, read whole metrics from a Prometheus in the last day. This is not
// in its query log. It is only known if the Prometheus scrapes itself.
func (c *Client) IsReadByOthers(ctx context.Context) (bool, error) {
	n, err := c.Value(ctx, `count(increase(prometheus_http_requests_total{handler=~"/federate|/api/v1/read"}[1d]) > 0)`)
	return n > 0, err
}

// MetricNames returns the metrics of the last hour that a selector such as
// {job="api"} fits.
func (c *Client) MetricNames(ctx context.Context, selector string) ([]string, error) {
	return c.names(ctx, "api/v1/label/__name__/values", selector)
}

// LabelNames returns the names of the labels that a metric had in the last
// hour, without the metric name itself.
func (c *Client) LabelNames(ctx context.Context, metric string) ([]string, error) {
	names, err := c.names(ctx, "api/v1/labels", Selector(metric))
	return slices.DeleteFunc(names, func(name string) bool { return name == "__name__" }), err
}

// LabelValues returns the values that a label had in the last hour.
func (c *Client) LabelValues(ctx context.Context, label string) ([]string, error) {
	return c.names(ctx, "api/v1/label/"+url.PathEscape(label)+"/values", "")
}

func (c *Client) names(ctx context.Context, path, selector string) ([]string, error) {
	var response struct {
		Data []string `json:"data"`
	}
	query := url.Values{
		"start": {strconv.FormatInt(c.now.Add(-time.Hour).Unix(), 10)},
		"end":   {strconv.FormatInt(c.now.Unix(), 10)},
	}
	if selector != "" {
		query.Set("match[]", selector)
	}
	err := c.api.GetJSON(ctx, path, query, &response)
	return response.Data, err
}

// Types returns the type of each metric, such as "counter" or "gauge", as far
// as the server knows them. Not every setup sends types to Mimir. A metric with
// different types in different places gets the type "unknown".
func (c *Client) Types(ctx context.Context) (map[string]string, error) {
	var response struct {
		Data map[string][]struct {
			Type string `json:"type"`
		} `json:"data"`
	}
	err := c.api.GetJSON(ctx, "api/v1/metadata", nil, &response)
	var status httpapi.StatusError
	if errors.As(err, &status) && status.Code == http.StatusNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading metric types: %w", err)
	}
	types := map[string]string{}
	for name, entries := range response.Data {
		for _, entry := range entries {
			if known, ok := types[name]; ok && known != entry.Type {
				types[name] = "unknown"
				break
			}
			types[name] = entry.Type
		}
	}
	return types, nil
}

// Value runs a query that returns a single number, such as count(up). It
// returns 0 if the result is empty.
func (c *Client) Value(ctx context.Context, query string) (int, error) {
	var response struct {
		Data struct {
			Result []struct {
				Value [2]any `json:"value"` // time, and the value as text
			} `json:"result"`
		} `json:"data"`
	}
	err := c.api.GetJSON(ctx, "api/v1/query", url.Values{
		"query": {query + httpapi.QueryMark},
		"time":  {strconv.FormatInt(c.now.Unix(), 10)},
	}, &response)
	if err != nil || len(response.Data.Result) == 0 {
		return 0, err
	}
	text, _ := response.Data.Result[0].Value[1].(string)
	value, err := strconv.ParseFloat(text, 64)
	if err != nil || len(response.Data.Result) > 1 {
		return 0, errors.New("the answer to a query is not a single number")
	}
	return int(value), nil
}

// Selector returns the PromQL selector for a metric. This form also works for
// names with unusual characters.
func Selector(metric string) string {
	return LabelSelector("__name__", metric)
}

// LabelSelector returns the PromQL selector for one value of a label.
func LabelSelector(label, value string) string {
	return "{" + label + "=" + strconv.Quote(value) + "}"
}
