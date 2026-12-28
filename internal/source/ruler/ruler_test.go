package ruler

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/djordjelakicevic/seriesprune/internal/source/httpapi"
)

func TestStored(t *testing.T) {
	const twoNamespaces = `
b:
  - name: g2
    rules:
      - alert: Down
        expr: up == 0
        for: 5m
a:
  - name: g1
    interval: 1m
    rules:
      - record: job:up:sum
        expr: sum by (job) (up)
`
	tests := []struct {
		name, body string
		status     int
		want       []Rule
		wantErr    bool
	}{
		{name: "two namespaces", body: twoNamespaces, status: 200, want: []Rule{
			{Namespace: "a", Group: "g1", Name: "job:up:sum", Expr: "sum by (job) (up)", Records: true},
			{Namespace: "b", Group: "g2", Name: "Down", Expr: "up == 0"},
		}},
		{name: "no rules", body: "{}\n", status: 200},
		{name: "not YAML", body: "<html>: [", status: 200, wantErr: true},
		{name: "no access", body: "no org id", status: 401, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/prometheus/config/v1/rules" {
					t.Errorf("path = %s", r.URL.Path)
				}
				if got := r.Header.Get("X-Scope-OrgID"); got != "demo" {
					t.Errorf("X-Scope-OrgID = %q, want demo", got)
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer server.Close()

			api, err := httpapi.New(server.URL+"/prometheus", httpapi.Header("", "demo"))
			if err != nil {
				t.Fatal(err)
			}
			client := New(api)
			got, err := client.Stored(t.Context())
			if (err != nil) != tt.wantErr {
				t.Fatalf("Stored() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("Stored() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestRunning(t *testing.T) {
	const answer = `{"status":"success","data":{"groups":[{"name":"g","file":"/rules.yaml","rules":[
		{"type":"recording","name":"job:up:sum","query":"sum by (job) (up)","health":"ok"},
		{"type":"alerting","name":"Down","query":"up == 0","state":"inactive","alerts":[]}]}]}}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/rules" {
			t.Errorf("path = %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(answer))
	}))
	defer server.Close()
	api, err := httpapi.New(server.URL, httpapi.Header("", ""))
	if err != nil {
		t.Fatal(err)
	}
	client := New(api)
	got, err := client.Running(t.Context())
	want := []Rule{
		{Namespace: "/rules.yaml", Group: "g", Name: "job:up:sum", Expr: "sum by (job) (up)", Records: true},
		{Namespace: "/rules.yaml", Group: "g", Name: "Down", Expr: "up == 0"},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("Running() = %+v, %v, want %+v", got, err, want)
	}
}

// A server behind Thanos that doesn't answer leaves only a warning, with status
// 200. Its rules are missing, so this must be an error.
func TestRunningIncomplete(t *testing.T) {
	const answer = `{"status":"success","data":{"groups":[]},
		"warnings":["receiving rules from rules client: rpc error: code = Unavailable, 192.0.2.7:10901"]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(answer)) }))
	defer server.Close()
	api, err := httpapi.New(server.URL, httpapi.Header("", ""))
	if err != nil {
		t.Fatal(err)
	}
	_, err = New(api).Running(t.Context())
	if err == nil || !strings.Contains(err.Error(), "some are missing") || strings.Contains(err.Error(), "192.0.2.7") {
		t.Errorf("Running() error = %v, want it to say that rules are missing, without addresses", err)
	}
}
