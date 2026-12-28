package main

import (
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// prometheusServer is a Prometheus with a rule and three metrics, together with
// a Grafana without dashboards. Entries in changes replace its answers.
func prometheusServer(t *testing.T, changes map[string]string) string {
	t.Helper()
	answers := map[string]string{
		"/api/search":                     `[]`,
		"/api/ruler/grafana/api/v1/rules": `{}`,

		"/api/v1/status/buildinfo":      `{"data":{"version":"3.17.0"}}`,
		"/api/v1/status/config":         `{"data":{"yaml":"global: {}"}}`,
		"/api/v1/stores":                "404", // only Thanos has it
		"/api/v1/rules":                 `{"data":{"groups":[{"name":"g","file":"f","rules":[{"type":"alerting","name":"A","query":"sum(in_rule) > 1"}]}]}}`,
		"/api/v1/label/__name__/values": `{"data":["in_rule","in_log","unused"]}`,
		"/api/v1/label/job/values":      `{"data":["api"]}`,
		"/api/v1/metadata":              `{"data":{}}`,
		"/api/v1/labels":                `{"data":["__name__","instance","job"]}`,

		"count by": `{"data":{"result":[{"metric":{"__name__":"in_rule"},"value":[1,"1"]},
			{"metric":{"__name__":"in_log"},"value":[1,"1"]},{"metric":{"__name__":"unused"},"value":[1,"5"]}]}}`,
		"count(increase": `{"data":{"result":[]}}`,
		"count(":         `{"data":{"result":[{"value":[1,"1"]}]}}`,
	}
	for key, answer := range changes {
		answers[key] = answer
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.URL.Path
		// These two are asked to find out what the server is.
		isThanos := answers["/api/v1/stores"] != "404" && key != "/api/v1/stores" && key != "/api/v1/status/buildinfo"
		if key == "/api/v1/query" {
			query := r.FormValue("query")
			if !strings.HasSuffix(query, " # seriesprune") {
				t.Errorf("Prometheus can't tell this query from those of others: %s", query)
			}
			for _, key = range []string{"count by", "count(increase", "count("} {
				if strings.HasPrefix(query, key) {
					break
				}
			}
		}
		// By default, Thanos leaves out what it can't get.
		if ofGrafana := strings.HasPrefix(key, "/api/search") || strings.HasPrefix(key, "/api/ruler"); isThanos && !ofGrafana &&
			(r.FormValue("partial_response") != "false" || r.FormValue("dedup") != "false") {
			t.Errorf("Thanos isn't asked for a complete answer: %s", r.URL)
		}
		answer, ok := answers[key]
		if !ok || r.Method != http.MethodGet {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		switch answer {
		case "":
			http.Error(w, "no", http.StatusForbidden)
			return
		case "404":
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, answer)
	}))
	t.Cleanup(server.Close)
	for _, name := range []string{"GRAFANA_TOKEN", "GRAFANA_TOKEN_FILE", "PROMETHEUS_TOKEN", "PROMETHEUS_TOKEN_FILE", "THANOS_TOKEN", "THANOS_TOKEN_FILE"} {
		t.Setenv(name, "")
	}
	return server.URL
}

func writeQueryLog(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "query.log")
	line := fmt.Sprintf(`{"time":%q,"params":{"query":"in_log > 0"},"httpRequest":{"path":"/api/v1/query"}}`, time.Now().Format(time.RFC3339Nano))
	if err := os.WriteFile(path, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPrometheus(t *testing.T) {
	url := prometheusServer(t, nil)
	out, err := runCLI("recommend", "--grafana-url", url, "--prometheus-url", url, "--query-log", writeQueryLog(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"# What can be removed from Prometheus", "1 Prometheus rules and 1 logged queries",
		"Prometheus has 3 metrics with 7 active series", "| Drop metrics that nothing uses | 1 | 5 (71.4%) |", "| `unused` |",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output is missing %q:\n%s", want, out)
		}
	}
	for _, not := range []string{"Mimir", "remote_write", "Thanos", "| `in_log` | "} {
		if strings.Contains(out, not) {
			t.Errorf("output contains %q:\n%s", not, out)
		}
	}
}

// Use that can't be seen from Prometheus must be pointed out.
func TestPrometheusWarnings(t *testing.T) {
	tests := []struct {
		name    string
		changes map[string]string
		want    string
	}{
		{"remote write", map[string]string{"/api/v1/status/config": `{"data":{"yaml":"remote_write:\n- url: http://example.com/s3cret"}}`}, "to another system (remote_write)"},
		{"config not readable", map[string]string{"/api/v1/status/config": ""}, "can't find out whether Prometheus sends"},
		{"federation", map[string]string{"count(increase": `{"data":{"result":[{"value":[1,"1"]}]}}`}, "Thanos or another Prometheus, has read"},
		{"no rules", map[string]string{"/api/v1/rules": `{"data":{"groups":[]}}`}, "Prometheus has no rules"},
		{"no query log", nil, "no --loki-url or --query-log given"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := runCLI("analyze", "--prometheus-url", prometheusServer(t, tt.changes))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out, tt.want) || strings.Contains(out, "s3cret") {
				t.Errorf("output should contain %q, and no addresses:\n%s", tt.want, out)
			}
		})
	}
}

func TestPrometheusErrors(t *testing.T) {
	mimir := prometheusServer(t, map[string]string{"/api/v1/status/buildinfo": `{"data":{"application":"Grafana Mimir"}}`})
	tests := []struct {
		args    []string
		wantErr string
	}{
		{[]string{"--prometheus-url", mimir}, "Use --mimir-url"},
		{[]string{"--prometheus-url", prometheusServer(t, thanosAnswers(nil))}, "Use --thanos-url"},
		{[]string{"--prometheus-url", mimir, "--mimir-url", mimir}, "none of the others"},
		{[]string{"--prometheus-url", mimir, "--tenant", "x"}, "none of the others"},
		{[]string{"--mimir-url", mimir, "--query-log", "x"}, "--query-log only works with --prometheus-url"},
		{[]string{"--prometheus-url", prometheusServer(t, nil), "--query-log", "does-not-exist"}, "does-not-exist"},
	}
	for _, tt := range tests {
		if _, err := runCLI(append([]string{"analyze"}, tt.args...)...); err == nil || !strings.Contains(err.Error(), tt.wantErr) {
			t.Errorf("%v: error = %v, want it to mention %q", tt.args, err, tt.wantErr)
		}
	}
}

func TestGenerateForPrometheus(t *testing.T) {
	url := prometheusServer(t, map[string]string{"/api/v1/label/__name__/values": `{"data":["a_total","up"]}`})
	for target, want := range map[string]string{
		"prometheus":     "metric_relabel_configs:\n  - action: drop\n    source_labels: [__name__]",
		"servicemonitor": "metricRelabelings:\n  - action: drop\n    sourceLabels: [__name__]",
	} {
		out, err := runCLI("generate", writeReport(t, exampleReport), "--for", target, "--prometheus-url", url)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, want) || !strings.Contains(out, `# Job "api": 1 metrics`) {
			t.Errorf("--for %s: output is missing %q:\n%s", target, want, out)
		}
	}
}

// "mimirtool analyze" queries every metric. If that counted as use, nothing
// would look unused for as long as the query log goes back.
func TestQueryLogOfOtherTools(t *testing.T) {
	path := filepath.Join(t.TempDir(), "query.log")
	var lines strings.Builder
	for _, query := range []string{
		`in_log > 0`,
		`count by (job) (in_log{__ignore_usage__=""})`, `count by (job) (unused{__ignore_usage__=""})`,
	} {
		fmt.Fprintf(&lines, `{"time":%q,"params":{"query":%q},"httpRequest":{"path":"/api/v1/query"}}`+"\n", time.Now().Format(time.RFC3339Nano), query)
	}
	if err := os.WriteFile(path, []byte(lines.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	url := prometheusServer(t, nil)
	out, err := runCLI("analyze", "--prometheus-url", url, "--query-log", path, "--sources")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Read 1 logged queries, 1 different ones,",
		"Left out 2 logged queries of tools that only look at metrics",
		"unused\n  series: 5\n  used by nothing\n",
		"query log, other queries: 1 times", // in_log, once and not twice
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output is missing %q:\n%s", want, out)
		}
	}
}

// thanosAnswers are what a Thanos answers in another way than a Prometheus: here
// with two sidecars and a Ruler.
func thanosAnswers(changes map[string]string) map[string]string {
	answers := map[string]string{
		"/api/v1/stores": `{"data":{"rule":[{"lastError":null,"labelSets":[{"ruler":"a"}]}],
			"sidecar":[{"lastError":null,"labelSets":[{"cluster":"x","replica":"0"}]},{"lastError":null,"labelSets":[{"cluster":"x","replica":"1"}]}]}}`,
		"/api/v1/labels": `{"data":["__name__","cluster","instance","job","replica"]}`,
	}
	maps.Copy(answers, changes)
	return answers
}

func TestThanos(t *testing.T) {
	url := prometheusServer(t, thanosAnswers(nil))
	out, err := runCLI("recommend", "--grafana-url", url, "--thanos-url", url)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"# What can be removed from Thanos", "1 Thanos rules", "Thanos has 3 metrics with 7 active series. Series are counted in every replica.",
		"Rulers 1, others 2", "no --loki-url given", "| `unused` |",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output is missing %q:\n%s", want, out)
		}
	}
	for _, not := range []string{"Mimir", "Prometheus", "knows no Thanos Ruler"} {
		if strings.Contains(out, not) {
			t.Errorf("output contains %q:\n%s", not, out)
		}
	}
}

// If a part of Thanos is down, metrics that are in use would look unused.
func TestThanosIncomplete(t *testing.T) {
	const down = `{"data":{"rule":[{"name":"192.0.2.7:10901","lastError":"rpc error","labelSets":[]}],"sidecar":[{"lastError":null}]}}`
	tests := []struct {
		name    string
		changes map[string]string
		wantErr string // or else a warning
		want    string
	}{
		{"server down", map[string]string{"/api/v1/stores": down}, "1 of its 2 servers can't be reached", ""},
		{"rules missing", map[string]string{"/api/v1/rules": `{"data":{"groups":[]},"warnings":["192.0.2.7:10901 is down"]}`}, "some are missing", ""},
		{"no servers", map[string]string{"/api/v1/stores": `{"data":{}}`}, "no servers to get data from", ""},
		{"not a Thanos", map[string]string{"/api/v1/stores": "404"}, "this is no Thanos", ""},
		{"no Ruler", map[string]string{"/api/v1/stores": `{"data":{"sidecar":[{"lastError":null}]}}`}, "", "knows no Thanos Ruler"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := runCLI("analyze", "--thanos-url", prometheusServer(t, thanosAnswers(tt.changes)))
			if tt.wantErr == "" {
				if err != nil || !strings.Contains(out, tt.want) {
					t.Errorf("error = %v, output should contain %q:\n%s", err, tt.want, out)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) || strings.Contains(err.Error(), "192.0.2.7") {
				t.Errorf("error = %v, want it to mention %q, and no addresses", err, tt.wantErr)
			}
		})
	}
}

// Thanos adds these labels after scraping, so nothing can remove them there.
func TestThanosExternalLabels(t *testing.T) {
	url := prometheusServer(t, thanosAnswers(nil))
	a, err := readSources(t.Context(), io.Discard, sourceOptions{serverOptions: serverOptions{thanosURL: url}})
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]bool{"cluster": true, "replica": true, "ruler": true}; !maps.Equal(a.keepLabels, want) {
		t.Errorf("labels to keep = %v, want %v", a.keepLabels, want)
	}
}
