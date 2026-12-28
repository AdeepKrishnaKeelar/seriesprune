package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/spf13/cobra"

	"github.com/djordjelakicevic/seriesprune/internal/source/httpapi"
	"github.com/djordjelakicevic/seriesprune/internal/source/promapi"
)

// serverOptions say where the metrics are: in Mimir, in a Prometheus or in Thanos.
type serverOptions struct {
	mimirURL      string
	prometheusURL string
	thanosURL     string
	tenant        string
}

func (o *serverOptions) addFlags(cmd *cobra.Command) {
	flags := cmd.Flags()
	flags.StringVar(&o.mimirURL, "mimir-url", "", "Mimir that has the metrics, as in a Grafana data source (ends in /prometheus)")
	flags.StringVar(&o.prometheusURL, "prometheus-url", "", "Prometheus that has the metrics, if you don't use Mimir")
	flags.StringVar(&o.thanosURL, "thanos-url", "", "Thanos that has the metrics: its query frontend or its Querier")
	flags.StringVar(&o.tenant, "tenant", "", "Mimir tenant (X-Scope-OrgID)")
	cmd.MarkFlagsMutuallyExclusive("mimir-url", "prometheus-url", "thanos-url")
	cmd.MarkFlagsMutuallyExclusive("tenant", "prometheus-url")
	cmd.MarkFlagsMutuallyExclusive("tenant", "thanos-url")
}

func (o *serverOptions) isPrometheus() bool { return o.prometheusURL != "" }
func (o *serverOptions) isThanos() bool     { return o.thanosURL != "" }

// url returns the address of the server, or "" if there is none.
func (o *serverOptions) url() string { return o.mimirURL + o.prometheusURL + o.thanosURL } // only one is set

// name returns the name of the server for messages.
func (o *serverOptions) name() string {
	switch {
	case o.isPrometheus():
		return "Prometheus"
	case o.isThanos():
		return "Thanos"
	default:
		return "Mimir"
	}
}

func (o *serverOptions) flag() string {
	switch {
	case o.isPrometheus():
		return "--prometheus-url"
	case o.isThanos():
		return "--thanos-url"
	default:
		return "--mimir-url"
	}
}

func (o *serverOptions) token() (string, error) {
	switch {
	case o.isPrometheus():
		return secret("PROMETHEUS_TOKEN")
	case o.isThanos():
		return secret("THANOS_TOKEN")
	default:
		return secret("MIMIR_TOKEN")
	}
}

// connect returns a client for the server, once it is clear that it is of the
// right kind.
func (o *serverOptions) connect(ctx context.Context) (*httpapi.Client, error) {
	token, err := o.token()
	if err != nil {
		return nil, err
	}
	api, err := httpapi.New(o.url(), httpapi.Header(token, o.tenant))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", o.flag(), err)
	}
	switch {
	case o.isPrometheus():
		err = checkPrometheus(ctx, promapi.New(api))
	case o.isThanos():
		api.AlwaysSend(url.Values{
			// If a server behind Thanos doesn't answer, we want an error. By
			// default, Thanos leaves its data out and only adds a warning.
			"partial_response": {"false"},
			// Count the series of every replica, because all of them are stored.
			"dedup": {"false"},
		})
		err = checkThanos(ctx, promapi.New(api))
	default: // Mimir has APIs that nothing else has, so a mistake shows
	}
	if err != nil {
		return nil, err
	}
	return api, nil
}

// checkPrometheus returns an error if the server is something else.
func checkPrometheus(ctx context.Context, client *promapi.Client) error {
	// Mimir would answer everything that a Prometheus is asked. But its list of
	// running rules can be incomplete, and used metrics would look unused.
	mimir, err := client.IsMimir(ctx)
	if err != nil {
		return fmt.Errorf("reading Prometheus: %w", err)
	}
	if mimir {
		return errors.New("--prometheus-url: this is a Mimir. Use --mimir-url")
	}
	// The same goes for Thanos if one of its servers is down. An error is what a
	// Prometheus answers here, so it is no problem.
	if _, err := client.Stores(ctx); err == nil {
		return errors.New("--prometheus-url: this is a Thanos. Use --thanos-url")
	}
	return nil
}

// checkThanos returns an error if the server is no Thanos, or if a part of its
// data is missing.
func checkThanos(ctx context.Context, client *promapi.Client) error {
	stores, err := client.Stores(ctx)
	var status httpapi.StatusError
	if errors.As(err, &status) && status.Code == http.StatusNotFound {
		return fmt.Errorf("--thanos-url: this is no Thanos query frontend or Querier: %w", err)
	}
	if err != nil {
		return fmt.Errorf("reading Thanos: %w", err)
	}
	if stores.Down > 0 {
		return fmt.Errorf("reading Thanos: %d of its %d servers can't be reached, so rules and metrics could be missing. "+
			"The page \"Stores\" of the Thanos Querier shows which. Try again when all of them run", stores.Down, stores.Rulers+stores.Others)
	}
	if stores.Rulers+stores.Others == 0 {
		return errors.New("reading Thanos: it has no servers to get data from. Look at the page \"Stores\" of the Thanos Querier")
	}
	return nil
}
