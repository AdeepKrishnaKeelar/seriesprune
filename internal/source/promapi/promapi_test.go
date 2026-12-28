package promapi

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/djordjelakicevic/seriesprune/internal/source/httpapi"
)

func fakeMimir(t *testing.T, path, answer string) (*Client, *http.Request) {
	t.Helper()
	var last http.Request
	mux := http.NewServeMux()
	mux.HandleFunc("GET /prometheus/"+path, func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		last = *r
		fmt.Fprint(w, answer)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	api, err := httpapi.New(server.URL+"/prometheus", httpapi.Header("", ""))
	if err != nil {
		t.Fatal(err)
	}
	return New(api), &last
}

func TestNames(t *testing.T) {
	client, request := fakeMimir(t, "api/v1/labels", `{"data":["__name__","job","pod"]}`)
	got, err := client.LabelNames(t.Context(), "up")
	if err != nil || !reflect.DeepEqual(got, []string{"job", "pod"}) {
		t.Errorf("LabelNames() = %q, %v", got, err)
	}
	if match := request.Form.Get("match[]"); match != `{__name__="up"}` || request.Form.Get("start") == "" {
		t.Errorf("asked for %v", request.Form)
	}

	client, request = fakeMimir(t, "api/v1/label/__name__/values", `{"data":["a","b"]}`)
	got, err = client.MetricNames(t.Context(), `{job="x"}`)
	if err != nil || !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("MetricNames() = %q, %v", got, err)
	}
	if match := request.Form.Get("match[]"); match != `{job="x"}` {
		t.Errorf("asked for %q", match)
	}

	client, request = fakeMimir(t, "api/v1/label/job/values", `{"data":["x"]}`)
	got, err = client.LabelValues(t.Context(), "job")
	if err != nil || !reflect.DeepEqual(got, []string{"x"}) || request.Form.Has("match[]") {
		t.Errorf("LabelValues() = %q, %v; asked for %v", got, err, request.Form)
	}
}

func TestTypes(t *testing.T) {
	client, _ := fakeMimir(t, "api/v1/metadata", `{"data":{"a":[{"type":"counter"},{"type":"counter"}],
		"b":[{"type":"gauge"}],"c":[{"type":"gauge"},{"type":"counter"},{"type":"gauge"}]}}`)
	got, err := client.Types(t.Context())
	want := map[string]string{"a": "counter", "b": "gauge", "c": "unknown"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Types() = %v, %v, want %v", got, err, want)
	}

	// Without this API the types are simply not known.
	client, _ = fakeMimir(t, "something/else", "")
	if got, err := client.Types(t.Context()); err != nil || len(got) != 0 {
		t.Errorf("Types() = %v, %v, want nothing", got, err)
	}
}

func TestValue(t *testing.T) {
	tests := []struct {
		result  string
		want    int
		wantErr string
	}{
		{`[{"metric":{},"value":[1700000000,"42"]}]`, 42, ""},
		{`[{"metric":{},"value":[1700000000,"1.2e+06"]}]`, 1200000, ""},
		{`[]`, 0, ""},
		{`[{"value":[1,"1"]},{"value":[1,"2"]}]`, 0, "not a single number"},
	}
	for _, tt := range tests {
		client, _ := fakeMimir(t, "api/v1/query", `{"data":{"result":`+tt.result+`}}`)
		got, err := client.Value(t.Context(), "count(up)")
		if got != tt.want || (err == nil) != (tt.wantErr == "") || err != nil && !strings.Contains(err.Error(), tt.wantErr) {
			t.Errorf("%s: Value() = %d, %v", tt.result, got, err)
		}
	}
}

func TestIsMimir(t *testing.T) {
	for answer, want := range map[string]bool{
		`{"data":{"application":"Grafana Mimir","version":"3.2.6"}}`: true,
		`{"data":{"version":"3.17.0","goVersion":"go1.27.4"}}`:       false,
	} {
		client, _ := fakeMimir(t, "api/v1/status/buildinfo", answer)
		if got, err := client.IsMimir(t.Context()); err != nil || got != want {
			t.Errorf("IsMimir() = %v, %v for %s", got, err, answer)
		}
	}
}

func TestStores(t *testing.T) {
	// The answer of a real Thanos 0.42.5, shortened, with other addresses.
	client, _ := fakeMimir(t, "api/v1/stores", `{"status":"success","data":{
		"rule":[{"name":"192.0.2.1:10901","lastError":"rpc error: code = Unavailable","labelSets":[{"ruler":"a"}]}],
		"sidecar":[{"name":"192.0.2.2:10901","lastError":null,"labelSets":[{"cluster":"x","replica":"0"}]},
			{"name":"192.0.2.3:10901","lastError":null,"labelSets":[{"cluster":"x","replica":"1"},{"cluster":"y"}]}]}}`)
	got, err := client.Stores(t.Context())
	want := Stores{Rulers: 1, Others: 2, Down: 1, ExternalLabels: []string{"cluster", "replica", "ruler"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Stores() = %+v, %v, want %+v", got, err, want)
	}

	// A Prometheus doesn't have this API.
	client, _ = fakeMimir(t, "something/else", "")
	if _, err := client.Stores(t.Context()); err == nil {
		t.Error("Stores() should fail if the server is no Thanos")
	}
}

func TestSendsCopies(t *testing.T) {
	tests := []struct {
		config        string
		want, wantErr bool
	}{
		{`global:\n  scrape_interval: 30s\n`, false, false},
		{`remote_write:\n- url: http://example.com/push\n  name: x\n`, true, false},
		{`remote_write: []\n`, false, false},
		{`remote_write: "secret-in-a-broken-config`, false, true},
	}
	for _, tt := range tests {
		client, _ := fakeMimir(t, "api/v1/status/config", `{"data":{"yaml":"`+strings.ReplaceAll(tt.config, `"`, `\"`)+`"}}`)
		got, err := client.SendsCopies(t.Context())
		if got != tt.want || (err != nil) != tt.wantErr {
			t.Errorf("SendsCopies() = %v, %v for %s", got, err, tt.config)
		}
		if err != nil && strings.Contains(err.Error(), "secret") {
			t.Errorf("the error quotes the config: %v", err)
		}
	}
}
