package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/djordjelakicevic/seriesprune/internal/source/promapi"
)

// serverOptions say where the metrics are: in Mimir or in a Prometheus.
type serverOptions struct {
	mimirURL      string
	prometheusURL string
	tenant        string
}

func (o *serverOptions) addFlags(cmd *cobra.Command) {
	flags := cmd.Flags()
	flags.StringVar(&o.mimirURL, "mimir-url", "", "Mimir that has the metrics, as in a Grafana data source (ends in /prometheus)")
	flags.StringVar(&o.prometheusURL, "prometheus-url", "", "Prometheus that has the metrics, if you don't use Mimir")
	flags.StringVar(&o.tenant, "tenant", "", "Mimir tenant (X-Scope-OrgID)")
	cmd.MarkFlagsMutuallyExclusive("mimir-url", "prometheus-url")
	cmd.MarkFlagsMutuallyExclusive("tenant", "prometheus-url")
}

// isPrometheus is true for a Prometheus, and false for Mimir.
func (o *serverOptions) isPrometheus() bool { return o.prometheusURL != "" }

// url returns the address of the server, or "" if there is none.
func (o *serverOptions) url() string { return o.mimirURL + o.prometheusURL } // only one is set

// name returns the name of the server for messages.
func (o *serverOptions) name() string {
	if o.isPrometheus() {
		return "Prometheus"
	}
	return "Mimir"
}

func (o *serverOptions) flag() string {
	if o.isPrometheus() {
		return "--prometheus-url"
	}
	return "--mimir-url"
}

func (o *serverOptions) token() (string, error) {
	if o.isPrometheus() {
		return secret("PROMETHEUS_TOKEN")
	}
	return secret("MIMIR_TOKEN")
}

// connect returns a client for the server, once it is clear that it is of the
// right kind.
func (o *serverOptions) connect(ctx context.Context) (*promapi.Client, error) {
	token, err := o.token()
	if err != nil {
		return nil, err
	}
	client, err := promapi.New(o.url(), token, o.tenant)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", o.flag(), err)
	}
	if !o.isPrometheus() {
		return client, nil // Mimir has APIs that nothing else has, so a mistake shows
	}
	// Mimir would answer everything that a Prometheus is asked. But its list of
	// running rules can be incomplete, and used metrics would look unused.
	mimir, err := client.IsMimir(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading Prometheus: %w", err)
	}
	if mimir {
		return nil, errors.New("--prometheus-url: this is a Mimir. Use --mimir-url")
	}
	return client, nil
}
