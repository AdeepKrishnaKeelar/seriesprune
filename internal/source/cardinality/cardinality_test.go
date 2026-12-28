package cardinality

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/djordjelakicevic/seriesprune/internal/source/httpapi"
)

// fakeMimir has the given metrics. Like Mimir, it returns no more than limit
// metrics per request, but does say how many there are.
func fakeMimir(t *testing.T, series map[string]int, limit int) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /prometheus/api/v1/label/__name__/values", func(w http.ResponseWriter, _ *http.Request) {
		names := []string{"gone"} // no active series any more
		for name := range series {
			names = append(names, name)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": names})
	})
	mux.HandleFunc("GET /prometheus/api/v1/cardinality/label_values", func(w http.ResponseWriter, r *http.Request) {
		if len(r.URL.String()) > 8000 {
			t.Errorf("URL has %d characters", len(r.URL.String()))
		}
		pattern, err := strconv.Unquote(strings.TrimSuffix(strings.TrimPrefix(r.FormValue("selector"), "{__name__=~"), "}"))
		if err != nil {
			t.Errorf("bad selector %s", r.FormValue("selector"))
		}
		selected := regexp.MustCompile("^(?:" + pattern + ")$")
		var found []string
		total := 0
		for name, n := range series {
			if selected.MatchString(name) {
				total++
				if len(found) < limit {
					found = append(found, fmt.Sprintf(`{"label_value":%q,"series_count":%d}`, name, n))
				}
			}
		}
		fmt.Fprintf(w, `{"labels":[{"label_values_count":%d,"cardinality":[%s]}]}`, total, strings.Join(found, ","))
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func TestSeriesCounts(t *testing.T) {
	series := map[string]int{"with.dot": 7}
	for i := range 3 * maxMetrics {
		series[fmt.Sprintf("metric_with_a_name_of_normal_length_%d", i)] = i + 1
	}
	api, err := httpapi.New(fakeMimir(t, series, maxMetrics).URL+"/prometheus", httpapi.Header("", "demo"))
	if err != nil {
		t.Fatal(err)
	}
	client := New(api)
	got, err := client.FromMimir(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(series) {
		t.Errorf("got %d metrics, want %d", len(got), len(series))
	}
	for name, n := range series {
		if got[name] != n {
			t.Fatalf("%s has %d series, want %d", name, got[name], n)
		}
	}
}

// A Mimir with a lower limit than ours must cause an error, not missing metrics.
func TestSeriesCountsIncomplete(t *testing.T) {
	api, err := httpapi.New(fakeMimir(t, map[string]int{"a": 1, "b": 1, "c": 1}, 2).URL+"/prometheus", httpapi.Header("", ""))
	if err != nil {
		t.Fatal(err)
	}
	client := New(api)
	if _, err := client.FromMimir(t.Context()); err == nil || !strings.Contains(err.Error(), "2 of 3 metrics") {
		t.Errorf("error = %v, want it to say that the answer is incomplete", err)
	}
}

func TestFromPrometheus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/label/__name__/values":
			fmt.Fprint(w, `{"data":["a","b.c","gone"]}`)
		case "/api/v1/query":
			if want := `count by (__name__) ({__name__=~"a|b\\.c|gone"}) # seriesprune`; r.FormValue("query") != want {
				t.Errorf("query = %s, want %s", r.FormValue("query"), want)
			}
			fmt.Fprint(w, `{"data":{"resultType":"vector","result":[{"metric":{"__name__":"a"},"value":[1.5,"1234567"]},{"metric":{"__name__":"b.c"},"value":[1.5,"2"]}]}}`)
		default:
			t.Errorf("path = %s", r.URL.Path)
		}
	}))
	defer server.Close()
	api, err := httpapi.New(server.URL, httpapi.Header("", ""))
	if err != nil {
		t.Fatal(err)
	}
	client := New(api)
	got, err := client.FromPrometheus(t.Context())
	if want := map[string]int{"a": 1234567, "b.c": 2}; err != nil || !maps.Equal(got, want) {
		t.Errorf("FromPrometheus() = %v, %v, want %v", got, err, want)
	}
}
