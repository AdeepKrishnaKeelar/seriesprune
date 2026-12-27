package main

import (
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func gzipBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func writeFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestQueryLogGzipMatchesPlain(t *testing.T) {
	url := prometheusServer(t, nil)
	plain := writeQueryLog(t)
	data, err := os.ReadFile(plain)
	if err != nil {
		t.Fatal(err)
	}
	compressed := writeFile(t, "query.log.1.gz", gzipBytes(t, data))

	want, err := runCLI("analyze", "--prometheus-url", url, "--query-log", plain)
	if err != nil {
		t.Fatal(err)
	}
	got, err := runCLI("analyze", "--prometheus-url", url, "--query-log", compressed)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("gzip log gave a different result:\n%s\nwant:\n%s", got, want)
	}
	if !strings.Contains(got, "in_log") {
		t.Errorf("output does not mention the logged metric:\n%s", got)
	}
}

func TestQueryLogDamagedGzipNamesFile(t *testing.T) {
	url := prometheusServer(t, nil)
	plain := writeQueryLog(t)
	data, err := os.ReadFile(plain)
	if err != nil {
		t.Fatal(err)
	}
	full := gzipBytes(t, bytes.Repeat(data, 2000))
	for name, content := range map[string][]byte{
		"bad-header.log.gz": {0x1f, 0x8b, 0x00, 0x01},
		"cut-off.log.gz":    full[:len(full)/2],
	} {
		path := writeFile(t, name, content)
		_, err := runCLI("analyze", "--prometheus-url", url, "--query-log", path)
		if err == nil {
			t.Errorf("%s: damaged gzip file was accepted", name)
			continue
		}
		if !strings.Contains(err.Error(), name) {
			t.Errorf("%s: error does not name the file: %v", name, err)
		}
	}
}

func TestQueryLogEmptyFileStillWorks(t *testing.T) {
	url := prometheusServer(t, nil)
	empty := writeFile(t, "query.log", nil)
	_, errEmpty := runCLI("analyze", "--prometheus-url", url, "--query-log", empty)
	emptyGz := writeFile(t, "query.log.1.gz", gzipBytes(t, nil))
	_, errGz := runCLI("analyze", "--prometheus-url", url, "--query-log", emptyGz)
	if (errEmpty == nil) != (errGz == nil) {
		t.Errorf("empty plain file: %v; empty gzip file: %v", errEmpty, errGz)
	}
	if errEmpty != nil && errGz != nil && errEmpty.Error() != errGz.Error() {
		t.Errorf("empty plain file: %v; empty gzip file: %v", errEmpty, errGz)
	}
	// An empty gzip file together with a real log reads like the real log alone.
	plain := writeQueryLog(t)
	want, err := runCLI("analyze", "--prometheus-url", url, "--query-log", plain)
	if err != nil {
		t.Fatal(err)
	}
	got, err := runCLI("analyze", "--prometheus-url", url, "--query-log", plain, "--query-log", emptyGz)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("adding an empty gzip file changed the result")
	}
}
