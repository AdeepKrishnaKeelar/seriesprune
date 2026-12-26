// Package ruler reads recording and alerting rules from Mimir or Prometheus.
package ruler

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"go.yaml.in/yaml/v3"

	"github.com/djordjelakicevic/seriesprune/internal/source/httpapi"
)

// Rule is one recording or alerting rule.
type Rule struct {
	Namespace string // in Prometheus, the file
	Group     string
	Name      string // the recorded metric, or the name of the alert
	Expr      string // PromQL
	Records   bool   // a recording rule: its result is stored as the metric Name
}

// Client reads rules from one Prometheus, or one Mimir tenant.
type Client struct {
	api *httpapi.Client
}

// New returns a client for a Prometheus, or for Mimir's Prometheus API, for
// example http://mimir:8080/prometheus. tenant is for Mimir, and may be empty.
func New(baseURL, token, tenant string) (*Client, error) {
	api, err := httpapi.New(baseURL, httpapi.Header(token, tenant))
	if err != nil {
		return nil, err
	}
	return &Client{api: api}, nil
}

// Stored returns all rules of a Mimir tenant.
//
// It reads the stored rules (config/v1/rules) and not the ones being evaluated
// (api/v1/rules): the latter stays empty, without an error, until the ruler has
// loaded them, and a missed rule could make a needed metric look unused.
func (c *Client) Stored(ctx context.Context) ([]Rule, error) {
	body, err := c.api.Get(ctx, "config/v1/rules", nil)
	if err != nil {
		return nil, fmt.Errorf("reading rules: %w", err)
	}

	var namespaces map[string][]struct {
		Name  string `yaml:"name"`
		Rules []struct {
			Record string `yaml:"record"`
			Alert  string `yaml:"alert"`
			Expr   string `yaml:"expr"`
		} `yaml:"rules"`
	}
	if err := yaml.Unmarshal(body, &namespaces); err != nil {
		return nil, fmt.Errorf("reading rules: response is not the expected YAML: %w", err)
	}

	var rules []Rule
	for _, namespace := range slices.Sorted(maps.Keys(namespaces)) {
		for _, group := range namespaces[namespace] {
			for _, r := range group.Rules {
				rules = append(rules, Rule{
					Namespace: namespace,
					Group:     group.Name,
					Name:      r.Record + r.Alert, // only one of them is set
					Expr:      r.Expr,
					Records:   r.Record != "",
				})
			}
		}
	}
	return rules, nil
}

// Running returns the rules that a Prometheus runs. It has no list of stored
// rules, but unlike Mimir it only answers once it has loaded them all.
func (c *Client) Running(ctx context.Context) ([]Rule, error) {
	var response struct {
		Data struct {
			Groups []struct {
				Name  string `json:"name"`
				File  string `json:"file"`
				Rules []struct {
					Type  string `json:"type"`
					Name  string `json:"name"`
					Query string `json:"query"`
				} `json:"rules"`
			} `json:"groups"`
		} `json:"data"`
	}
	if err := c.api.GetJSON(ctx, "api/v1/rules", nil, &response); err != nil {
		return nil, fmt.Errorf("reading rules: %w", err)
	}
	var rules []Rule
	for _, group := range response.Data.Groups {
		for _, r := range group.Rules {
			rules = append(rules, Rule{
				Namespace: group.File, Group: group.Name, Name: r.Name, Expr: r.Query, Records: r.Type == "recording",
			})
		}
	}
	return rules, nil
}
