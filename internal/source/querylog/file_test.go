package querylog

import (
	"io"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestReadFiles(t *testing.T) {
	const version3 = `
time=2026-01-02T00:00:00.000Z level=INFO source=main.go:1 msg="Server is ready to receive web requests."
{"time":"2025-12-31T23:59:59Z","level":"INFO","msg":"promql query logged","params":{"query":"too_early"},"httpRequest":{"path":"/api/v1/query"}}
{"time":"2026-01-02T01:00:00Z","level":"INFO","msg":"promql query logged","params":{"query":"sum(\n  up\n)","step":0},"stats":{},"httpRequest":{"clientIP":"127.0.0.1","method":"POST","path":"/prefix/api/v1/query"}}
{"time":"2026-01-02T02:00:00Z","level":"INFO","msg":"promql query logged","params":{"query":"slow"},"error":"query timed out","httpRequest":{"path":"/api/v1/query_range"}}
{"time":"2026-01-02T03:00:00Z","level":"INFO","msg":"promql query logged","params":{"query":"from_a_rule"},"ruleGroup":{"file":"/r.yaml","name":"g"}}
{"time":"2026-01-02T04:00:00Z","level":"INFO","msg":"promql query logged","params":{"query":"count(ours) # seriesprune"},"httpRequest":{"path":"/api/v1/query"}}
{"time":"2026-01-02T05:00:00Z","level":"INFO","msg":"promql query logged","params":{"query":"cut
{"some":"other JSON"}
`
	const version2 = `{"httpRequest":{"clientIP":"127.0.0.1","method":"GET","path":"/api/v1/query"},"params":{"end":"2026-01-01T12:00:00Z","query":"up"},"stats":{},"ts":"2026-01-01T12:00:00Z"}`

	got, err := ReadFiles([]io.Reader{strings.NewReader(version3), strings.NewReader(version2)}, start)
	if err != nil {
		t.Fatal(err)
	}
	day := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	want := Log{
		Oldest: start.Add(12 * time.Hour), Unreadable: 1,
		Queries: []Query{
			{"slow", 1, day.Add(2 * time.Hour), true},
			{"sum(\n  up\n)", 1, day.Add(time.Hour), false},
			{"up", 1, start.Add(12 * time.Hour), false},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ReadFiles() =\n%+v\nwant\n%+v", got, want)
	}
}

// A log that was rotated can have only our own queries and those of rules left.
// That must look like an empty log, not like one that shows no use.
func TestReadFilesOnlyOwn(t *testing.T) {
	const log = `{"time":"2026-01-02T03:00:00Z","params":{"query":"from_a_rule"},"ruleGroup":{"file":"/r.yaml","name":"g"}}
{"time":"2026-01-02T04:00:00Z","params":{"query":"count(ours) # seriesprune"},"httpRequest":{"path":"/api/v1/query"}}`
	got, err := ReadFiles([]io.Reader{strings.NewReader(log)}, start)
	if err != nil || !reflect.DeepEqual(got, Log{}) {
		t.Errorf("ReadFiles() = %+v, %v, want an empty log", got, err)
	}
}
