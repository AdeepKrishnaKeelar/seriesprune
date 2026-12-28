package main

import (
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/djordjelakicevic/seriesprune/internal/promql"
	"github.com/djordjelakicevic/seriesprune/internal/recommend"
	"github.com/djordjelakicevic/seriesprune/internal/source/cardinality"
	"github.com/djordjelakicevic/seriesprune/internal/source/grafana"
	"github.com/djordjelakicevic/seriesprune/internal/source/promapi"
	"github.com/djordjelakicevic/seriesprune/internal/source/querylog"
	"github.com/djordjelakicevic/seriesprune/internal/source/ruler"
	"github.com/djordjelakicevic/seriesprune/internal/usage"
)

// accessHelp is part of the help text of every command that reads servers.
const accessHelp = `It only ever sends GET requests. Tokens are read from the environment, never from flags:
  GRAFANA_TOKEN or GRAFANA_TOKEN_FILE   service account token, role Viewer.
                                        It must be able to see every dashboard,
                                        including those in restricted folders.
  MIMIR_TOKEN or MIMIR_TOKEN_FILE       optional bearer token
  PROMETHEUS_TOKEN or PROMETHEUS_TOKEN_FILE   the same
  THANOS_TOKEN or THANOS_TOKEN_FILE     the same
  LOKI_TOKEN or LOKI_TOKEN_FILE         optional bearer token`

// sourceOptions say what to read.
type sourceOptions struct {
	serverOptions

	grafanaURL   string
	queryLogs    []string
	lokiURL      string
	lokiSelector string
	lokiTenant   string
	logDays      int
}

// addFlags adds the flags for the sources to a command.
func (o *sourceOptions) addFlags(cmd *cobra.Command) {
	flags := cmd.Flags()
	flags.StringVar(&o.grafanaURL, "grafana-url", "", "Grafana to read dashboards and alert rules from")
	o.serverOptions.addFlags(cmd)
	flags.StringArrayVar(&o.queryLogs, "query-log", nil, "query log that a Prometheus has written, see query_log_file in its config (repeatable)")
	flags.StringVar(&o.lokiURL, "loki-url", "", "Loki to read the query log of Mimir, Prometheus or Thanos from")
	flags.StringVar(&o.lokiSelector, "loki-selector", "", `Loki selector for the logs of Mimir, Prometheus or the Thanos query frontend, for example '{namespace="mimir"}'`)
	flags.StringVar(&o.lokiTenant, "loki-tenant", "", "Loki tenant (X-Scope-OrgID)")
	flags.IntVar(&o.logDays, "log-days", 30, "how many days of query log to read")
	cmd.MarkFlagsMutuallyExclusive("loki-url", "query-log")
}

func (o *sourceOptions) check() error {
	if o.lokiURL != "" && o.lokiSelector == "" {
		return errors.New(`--loki-url also needs --loki-selector, for example '{namespace="mimir"}'`)
	}
	if len(o.queryLogs) > 0 && !o.isPrometheus() {
		return errors.New("--query-log only works with --prometheus-url. The query log of Mimir or Thanos is read from Loki")
	}
	if o.logDays < 1 {
		return errors.New("--log-days must be at least 1")
	}
	return nil
}

// analysis collects what the sources say.
type analysis struct {
	log        io.Writer
	warnings   []string // everything that was passed to warn
	checked    recommend.Checked
	model      usage.Model
	unreadable int // queries that could not be parsed

	// shapes of the queries in dashboards, rules and alerts, to recognize them
	// in the query log
	shapes map[string]bool

	server     *promapi.Client // Mimir, Prometheus or Thanos; nil if neither is read
	series     map[string]int  // active series per metric; nil if not read
	recorded   map[string]bool // metrics that are made by recording rules
	keepLabels map[string]bool // labels whose values a dashboard lists for all metrics together

	// unnamed are the uses of selectors such as {job="api"}, see resolveUnnamed
	unnamed []unnamedUse
	// mentions are the queries that can't be parsed
	mentions []mention
	// anyMetric are the sources with a query that can read any metric
	anyMetric map[usage.Source]bool
}

type unnamedUse struct {
	source   usage.Source
	selector promql.Selector
}

type mention struct {
	source usage.Source
	query  string
}

// readSources reads all the sources in opts.
func readSources(ctx context.Context, log io.Writer, opts sourceOptions) (*analysis, error) {
	a := &analysis{
		log: log, shapes: map[string]bool{}, recorded: map[string]bool{},
		keepLabels: map[string]bool{}, anyMetric: map[usage.Source]bool{},
	}
	if opts.grafanaURL != "" {
		if err := a.addGrafana(ctx, opts.grafanaURL); err != nil {
			return nil, err
		}
	}
	if opts.url() != "" {
		if err := a.addServer(ctx, opts.serverOptions); err != nil {
			return nil, err
		}
	}
	if opts.lokiURL != "" || len(opts.queryLogs) > 0 {
		if err := a.addQueryLog(ctx, opts); err != nil {
			return nil, err
		}
	}
	for _, m := range a.mentions {
		a.model.Add(m.source, a.mentioned(m.query))
	}
	if err := a.resolveUnnamed(ctx, opts.name()); err != nil {
		return nil, err
	}
	if a.unreadable > 0 {
		a.warn("%d queries could not be understood. The metrics that they mention count as used.", a.unreadable)
	}
	return a, nil
}

// warn prints a warning, and keeps it for the report.
func (a *analysis) warn(format string, args ...any) {
	text := fmt.Sprintf(format, args...)
	a.warnings = append(a.warnings, text)
	fmt.Fprintf(a.log, "Warning: %s\n", text)
}

// add records that source uses the given selectors.
func (a *analysis) add(source usage.Source, selectors []promql.Selector) {
	var named []promql.Selector
	for _, s := range selectors {
		if s.Unnamed() {
			a.unnamed = append(a.unnamed, unnamedUse{source, s})
		} else {
			named = append(named, s)
		}
	}
	a.model.Add(source, named)
}

// addUnreadable records that source contains a query that can't be parsed.
func (a *analysis) addUnreadable(source usage.Source, query string) {
	a.unreadable++
	a.mentions = append(a.mentions, mention{source, query})
}

// mentioned returns the metrics that a query which can't be parsed mentions. It
// may need all of them, with all their labels.
func (a *analysis) mentioned(query string) []promql.Selector {
	var selectors []promql.Selector
	for _, word := range promql.Words(query) {
		if _, ok := a.series[word]; ok {
			selectors = append(selectors, promql.Selector{Metric: word, AllLabels: true, EachSeries: true})
		}
	}
	return selectors
}

// resolveUnnamed asks the server which metrics selectors without a metric name read.
// {job="api"} reads the metrics of one job, and counts as use of those. But
// {__name__=~".+"} reads everything. Counting that as use would mean that
// nothing is ever unused, so the source goes to anyMetric instead.
func (a *analysis) resolveUnnamed(ctx context.Context, server string) error {
	found := map[string][]string{} // the same selector is often used many times
	for _, use := range a.unnamed {
		if a.server == nil {
			a.model.Add(use.source, []promql.Selector{use.selector})
			continue
		}
		for _, lookup := range use.selector.Lookups {
			names, known := found[lookup]
			if !known && lookup != "" {
				var err error
				if names, err = a.server.MetricNames(ctx, lookup); err != nil {
					return fmt.Errorf("reading %s: finding the metrics of a query: %w", server, err)
				}
				names = slices.DeleteFunc(names, func(name string) bool { _, ok := a.series[name]; return !ok })
				found[lookup] = names
			}
			if lookup == "" || len(a.series) > 0 && len(names) == len(a.series) {
				a.anyMetric[use.source] = true
				a.model.Add(use.source, []promql.Selector{use.selector})
				continue
			}
			for _, name := range names {
				s := use.selector
				a.model.Add(use.source, []promql.Selector{{Metric: name, Labels: s.Labels, AllLabels: s.AllLabels, EachSeries: s.EachSeries}})
			}
		}
	}
	return nil
}

// addShape remembers a query that a dashboard, rule or alert contains.
func (a *analysis) addShape(query string) {
	if shape, err := promql.Shape(query); err == nil {
		a.shapes[shape] = true
	}
}

// warnMissing warns about sources that aren't read.
func (a *analysis) warnMissing(opts sourceOptions) {
	const text = "no %s given. Metrics that are only used there are shown as unused."
	if opts.grafanaURL == "" {
		a.warn(text, "--grafana-url")
	}
	if opts.lokiURL == "" && len(opts.queryLogs) == 0 {
		if opts.isPrometheus() {
			a.warn(text, "--loki-url or --query-log")
		} else {
			a.warn(text, "--loki-url")
		}
	}
}

// addGrafana adds the use by dashboards and by alert rules stored in Grafana.
func (a *analysis) addGrafana(ctx context.Context, url string) error {
	token, err := secret("GRAFANA_TOKEN")
	if err != nil {
		return err
	}
	client, err := grafana.New(url, token)
	if err != nil {
		return fmt.Errorf("--grafana-url: %w", err)
	}

	queries := 0
	dashboards, err := client.Dashboards(ctx)
	if err != nil {
		return fmt.Errorf("reading Grafana: %w", err)
	}
	for _, d := range dashboards {
		for _, label := range d.Labels {
			a.keepLabels[label] = true
		}
		for _, q := range d.Queries {
			queries++
			source := usage.Source{Kind: usage.Dashboard, Name: d.Title}
			selectors, err := promql.AnalyzeDashboard(q.Expr, d.Numbers)
			if err != nil {
				a.addUnreadable(source, q.Expr)
				a.warn("dashboard %q, %q: %v", d.Title, q.Panel, err)
				continue
			}
			a.add(source, selectors)
			a.addShape(q.Expr)
		}
	}

	alerts, err := client.Alerts(ctx)
	if err != nil {
		return fmt.Errorf("reading Grafana: %w", err)
	}
	for _, alert := range alerts {
		for _, query := range alert.Queries {
			source := usage.Source{Kind: usage.Alert, Name: alert.Title}
			selectors, err := promql.Analyze(query)
			if err != nil {
				a.addUnreadable(source, query)
				a.warn("Grafana alert %q: %v", alert.Title, err)
				continue
			}
			a.add(source, selectors)
			a.addShape(query)
		}
	}
	a.checked.Dashboards, a.checked.Alerts = len(dashboards), len(alerts)
	// Grafana leaves out what the token may not see without saying so.
	fmt.Fprintf(a.log, "Read %d dashboards with %d queries, and %d Grafana alert rules. Those hidden from this token are not included.\n",
		len(dashboards), queries, len(alerts))
	return nil
}

// addServer adds the use by recording and alerting rules in Mimir, Prometheus or
// Thanos, and reads the number of series per metric.
func (a *analysis) addServer(ctx context.Context, opts serverOptions) error {
	name := opts.name()
	api, err := opts.connect(ctx)
	if err != nil {
		return err
	}
	a.server = promapi.New(api)
	readRules, countSeries := ruler.New(api).Stored, cardinality.New(api).FromMimir
	if opts.isPrometheus() || opts.isThanos() {
		readRules, countSeries = ruler.New(api).Running, cardinality.New(api).FromPrometheus
	}

	rules, err := readRules(ctx)
	if err != nil {
		return fmt.Errorf("reading %s: %w", name, err)
	}
	for _, r := range rules {
		if r.Records {
			a.recorded[r.Name] = true
		}
		source := usage.Source{Kind: usage.Rule, Name: r.Name}
		selectors, err := promql.Analyze(r.Expr)
		if err != nil {
			a.addUnreadable(source, r.Expr)
			a.warn("rule %q in group %q: %v", r.Name, r.Group, err)
			continue
		}
		a.add(source, selectors)
		a.addShape(r.Expr)
	}
	a.checked.Rules = len(rules)
	fmt.Fprintf(a.log, "Read %d rules.\n", len(rules))

	if a.series, err = countSeries(ctx); err != nil {
		return fmt.Errorf("reading %s: %w", name, err)
	}
	total := 0
	for _, n := range a.series {
		total += n
	}
	fmt.Fprintf(a.log, "%s has %d metrics with %d active series.\n", name, len(a.series), total)
	if opts.isPrometheus() {
		a.warnCopies(ctx, len(rules))
	}
	if opts.isThanos() {
		return a.addThanos(ctx)
	}
	return nil
}

// addThanos looks at the servers behind Thanos. It runs after everything else
// was read: if one of them went away in the meantime, this notices it.
func (a *analysis) addThanos(ctx context.Context) error {
	if err := checkThanos(ctx, a.server); err != nil {
		return err
	}
	stores, err := a.server.Stores(ctx)
	if err != nil {
		return fmt.Errorf("reading Thanos: %w", err)
	}
	// These labels are not on the metrics when they are scraped, so nothing can
	// remove them there.
	for _, label := range stores.ExternalLabels {
		a.keepLabels[label] = true
	}
	// Thanos forgets a server that is down for some time, without saying so.
	fmt.Fprintf(a.log, "Thanos gets its data from these servers: Rulers %d, others %d. One that is down for long is not included.\n", stores.Rulers, stores.Others)
	fmt.Fprintln(a.log, "Series are counted in every replica, because each of them stores its own.")
	if stores.Rulers == 0 {
		a.warn("Thanos knows no Thanos Ruler. If you have one, connect it to the Querier or start it. Metrics that only its rules use are shown as unused.")
	}
	return nil
}

// warnCopies warns about use of a Prometheus that can't be seen from it. If one
// of the questions fails, for example because a proxy forbids it, the answer
// must not be taken for a no.
func (a *analysis) warnCopies(ctx context.Context, rules int) {
	const unseen = "What uses them there is not known here, and dropping a metric removes it there too."
	switch copies, err := a.server.SendsCopies(ctx); {
	case err != nil:
		a.warn("can't find out whether Prometheus sends its metrics elsewhere (remote_write): %v", err)
	case copies:
		a.warn("Prometheus sends its metrics to another system (remote_write). %s", unseen)
	}
	switch others, err := a.server.IsReadByOthers(ctx); {
	case err != nil:
		a.warn("can't find out whether other systems read from Prometheus: %v", err)
	case others:
		a.warn("another system, such as Thanos or another Prometheus, has read metrics from this one in the last day (/federate or remote read). %s", unseen)
	}
	if rules == 0 {
		a.warn("Prometheus has no rules. If they run somewhere else, such as in Thanos, metrics that only they use are shown as unused.")
	}
}

// addQueryLog adds the queries that were really run, from the log of Mimir,
// Prometheus or Thanos. Call it last: it tells queries of dashboards, rules and alerts
// from others by comparing them with those already read.
func (a *analysis) addQueryLog(ctx context.Context, opts sourceOptions) error {
	end := time.Now()
	start := end.AddDate(0, 0, -opts.logDays)
	var log querylog.Log
	var err error
	if len(opts.queryLogs) > 0 {
		log, err = readQueryLogFiles(opts.queryLogs, start)
	} else {
		log, err = readLoki(ctx, opts, start, end)
	}
	if err != nil {
		return err
	}

	runs, different, others, ignored := 0, 0, 0, 0
	for _, q := range log.Queries {
		if promql.AsksToBeIgnored(q.Expr) {
			ignored += q.Count
			continue
		}
		runs += q.Count
		different++
		selectors, err := promql.Analyze(q.Expr)
		if err != nil {
			if !q.Failed { // a query that never worked uses nothing
				a.unreadable++
				a.model.AddOthers(usage.Logged{Count: q.Count, Last: q.Last}, a.mentioned(q.Expr))
				a.warn("a query in the query log: %v", err)
			}
			continue
		}
		logged := usage.Logged{Count: q.Count, Last: q.Last}
		if shape, err := promql.Shape(q.Expr); err == nil && a.shapes[shape] {
			// What an unnamed selector reads is known from the dashboard itself.
			a.model.AddRuns(logged, slices.DeleteFunc(selectors, promql.Selector.Unnamed))
		} else {
			a.model.AddOthers(logged, selectors)
			others += q.Count
		}
	}
	a.unreadable += log.Unreadable
	a.checked.LoggedQueries, a.checked.LogSince = runs, log.Oldest.Format(time.DateOnly)
	fmt.Fprintf(a.log, "Read %d logged queries, %d different ones, since %s. Not counted: %d lookups of names and labels.\n",
		runs, different, log.Oldest.Format(time.DateOnly), log.Lookups)
	if ignored > 0 {
		fmt.Fprintf(a.log, "Left out %d logged queries of tools that only look at metrics, such as mimirtool. They are marked with __ignore_usage__.\n", ignored)
	}
	if len(a.shapes) > 0 {
		fmt.Fprintf(a.log, "%d of them are not in any dashboard, rule or alert that was read (\"other queries\").\n", others)
	}
	if log.Oldest.After(start.Add(24 * time.Hour)) {
		a.warn("the query log is shorter than %d days. Metrics that were only queried before it starts are not known.", opts.logDays)
	}
	return nil
}

func readLoki(ctx context.Context, opts sourceOptions, start, end time.Time) (querylog.Log, error) {
	token, err := secret("LOKI_TOKEN")
	if err != nil {
		return querylog.Log{}, err
	}
	client, err := querylog.New(opts.lokiURL, token, opts.lokiTenant)
	if err != nil {
		return querylog.Log{}, fmt.Errorf("--loki-url: %w", err)
	}
	var log querylog.Log
	switch {
	case opts.isPrometheus():
		log, err = client.ReadPrometheus(ctx, opts.lokiSelector, start, end)
	case opts.isThanos():
		log, err = client.ReadThanos(ctx, opts.lokiSelector, start, end)
	default:
		log, err = client.ReadMimir(ctx, opts.lokiSelector, opts.tenant, start, end)
	}
	switch {
	case err != nil:
		return log, fmt.Errorf("reading Loki: %w", err)
	case log.Oldest.IsZero() && opts.isPrometheus():
		return log, errors.New("reading Loki: no query log found: check --loki-selector, --loki-tenant and query_log_file in the config of Prometheus")
	case log.Oldest.IsZero() && opts.isThanos():
		return log, errors.New("reading Loki: no query log found: check --loki-selector, --loki-tenant, and that the Thanos query frontend runs with --query-frontend.log-queries-longer-than=-1s")
	case log.Oldest.IsZero():
		return log, errors.New("reading Loki: no query log found: check --loki-selector, --loki-tenant and --tenant")
	}
	return log, nil
}

func readQueryLogFiles(paths []string, start time.Time) (querylog.Log, error) {
	var files []io.Reader
	for _, path := range paths {
		file, err := os.Open(path) //nolint:gosec // the user chooses the file
		if err != nil {
			return querylog.Log{}, fmt.Errorf("--query-log: %w", err)
		}
		defer file.Close()
		reader, err := queryLogReader(file)
		if err != nil {
			return querylog.Log{}, fmt.Errorf("--query-log: %s: %w", path, err)
		}
		files = append(files, namedReader{reader: reader, path: path})
	}
	log, err := querylog.ReadFiles(files, start)
	if err != nil {
		return log, fmt.Errorf("--query-log: %w", err)
	}
	if log.Oldest.IsZero() {
		return log, errors.New("--query-log: no queries found that were sent to Prometheus in the last days (see --log-days). Was the log rotated? Give the older files too")
	}
	return log, nil
}

// queryLogReader returns a reader for a query log file. A gzip-compressed file,
// such as a rotated query.log.1.gz, is decompressed. Gzip files are recognized
// by their first two bytes (1f 8b), not by their name.
func queryLogReader(file *os.File) (io.Reader, error) {
	buffered := bufio.NewReader(file)
	magic, err := buffered.Peek(2)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(magic) < 2 || magic[0] != 0x1f || magic[1] != 0x8b {
		return buffered, nil
	}
	gz, err := gzip.NewReader(buffered)
	if err != nil {
		return nil, err
	}
	return gz, nil
}

// namedReader adds the file path to read errors, so a damaged file is named.
type namedReader struct {
	reader io.Reader
	path   string
}

func (n namedReader) Read(p []byte) (int, error) {
	read, err := n.reader.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		return read, fmt.Errorf("%s: %w", n.path, err)
	}
	return read, err
}

// secret reads a secret from the environment variable name, or from the file
// that the variable name_FILE points to. It returns "" if neither is set.
func secret(name string) (string, error) {
	if value := os.Getenv(name); value != "" {
		return value, nil
	}
	path := os.Getenv(name + "_FILE")
	if path == "" {
		return "", nil
	}
	data, err := os.ReadFile(path) //nolint:gosec // the user chooses the file
	if err != nil {
		return "", fmt.Errorf("%s_FILE: %w", name, err)
	}
	return strings.TrimSpace(string(data)), nil
}
