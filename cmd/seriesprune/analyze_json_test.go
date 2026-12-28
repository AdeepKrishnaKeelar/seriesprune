package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAnalyzeFormatJSON(t *testing.T) {
	var out, log bytes.Buffer
	cmd := analyzeCommand()
	cmd.SetOut(&out)
	cmd.SetErr(&log)
	cmd.SetArgs([]string{"--query", `sum by (job) (rate(http_requests_total{code="500"}[5m]))`, "--format", "json"})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	var got []map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, out.String())
	}
	if len(got) != 1 || got[0]["name"] != "http_requests_total" {
		t.Fatalf("unexpected entries: %v", got)
	}
	if strings.Contains(out.String(), "500") {
		t.Errorf("JSON contains a label value:\n%s", out.String())
	}
	if _, ok := got[0]["series"]; ok {
		t.Errorf("series is set although no server was read: %v", got[0])
	}
	lables, _ := json.Marshal(got[0]["labels"])
	if string(lables) != `["code","job"]` {
		t.Errorf("labels = %s", lables)
	}
	usedBy, _ := json.Marshal(got[0]["used_by"])
	if string(usedBy) != `[{"kind":"query","name":"--query 1"}]` {
		t.Errorf("used_by = %s", usedBy)
	}
}

func TestAnalyzeFormatTableIsDefault(t *testing.T) {
	query := `sum by (job) (rate(http_requests_total{code="500"}[5m]))`
	plain, err := runCLI("analyze", "--query", query)
	if err != nil {
		t.Fatal(err)
	}
	table, err := runCLI("analyze", "--query", query, "--format", "table")
	if err != nil {
		t.Fatal(err)
	}
	if plain != table || !strings.HasPrefix(plain, "METRIC") {
		t.Errorf("table output changed:\n%s\n%s", plain, table)
	}
}

func TestAnalyzeFormatJSONWithServerAndUnused(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /config/v1/rules", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "ns:\n- name: g\n  rules:\n  - {record: r, expr: 'sum(used_total)'}\n")
	})
	mux.HandleFunc("GET /api/v1/label/__name__/values", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"data":["cheap","expensive","used_total"]}`)
	})
	mux.HandleFunc("GET /api/v1/cardinality/label_values", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"labels":[{"label_values_count":3,"cardinality":[{"label_value":"cheap","series_count":1},
			{"label_value":"expensive","series_count":90},{"label_value":"used_total","series_count":9}]}]}`)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	t.Setenv("MIMIR_TOKEN", "")

	run := func(args ...string) (string, string, error) {
		var out, log bytes.Buffer
		cmd := rootCommand(info{version: "1.2.3"})
		cmd.SetOut(&out)
		cmd.SetErr(&log)
		cmd.SetArgs(args)
		err := cmd.Execute()
		return out.String(), log.String(), err
	}

	out, log, err := run("analyze", "--mimir-url", server.URL, "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	var all []struct {
		Name   string `json:"name"`
		Series *int   `json:"series"`
	}
	if err := json.Unmarshal([]byte(out), &all); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, out)
	}
	if len(all) != 3 || all[0].Name != "expensive" || all[0].Series == nil || *all[0].Series != 90 {
		t.Errorf("unexpected list: %s", out)
	}
	if !strings.Contains(log, "Warning: no --grafana-url given.") {
		t.Errorf("warnings are not on stderr:\n%s", log)
	}

	out, _, err = run("analyze", "--unused", "--mimir-url", server.URL, "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	var unused []unusedEntry
	if err := json.Unmarshal([]byte(out), &unused); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, out)
	}
	if len(unused) != 2 || unused[0] != (unusedEntry{Name: "expensive", Series: 90}) || unused[1] != (unusedEntry{Name: "cheap", Series: 1}) {
		t.Errorf("unexpected unused list: %s", out)
	}
}

func TestAnalyzeFormatBadValue(t *testing.T) {
	_, err := runCLI("analyze", "--query", "up", "--format", "yaml")
	if err == nil || !strings.Contains(err.Error(), "--format must be table or json") {
		t.Errorf("err = %v", err)
	}
	_, err = runCLI("analyze", "--query", "up", "--format", "json", "--sources")
	if err == nil || !strings.Contains(err.Error(), "--sources only works with --format table") {
		t.Errorf("err = %v", err)
	}
}

// A metric that only other logged queries use must not look unused.
func TestAnalyzeFormatJSONOtherLoggedQueries(t *testing.T) {
	url := prometheusServer(t, nil)
	var out, log bytes.Buffer
	cmd := rootCommand(info{version: "1.2.3"})
	cmd.SetOut(&out)
	cmd.SetErr(&log)
	cmd.SetArgs([]string{"analyze", "--prometheus-url", url, "--query-log", writeQueryLog(t), "--format", "json"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	var got []analyzeEntry
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, out.String())
	}
	if len(got) != 3 {
		t.Fatalf("want 3 metrics:\n%s", out.String())
	}
	others := map[string]int{}
	for _, e := range got {
		others[e.Name] = e.OtherQueries
	}
	want := map[string]int{"in_log": 1, "in_rule": 0, "unused": 0}
	for name, n := range want {
		if others[name] != n {
			t.Errorf("%s: other_logged_queries = %d, want %d\n%s", name, others[name], n, out.String())
		}
	}
	if !strings.Contains(out.String(), `"other_logged_queries": 0`) {
		t.Errorf("other_logged_queries is left out when it is 0:\n%s", out.String())
	}
}
