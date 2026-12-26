package querylog

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// maxLine is the longest line that is read from a file. Queries can be long.
const maxLine = 16 << 20 // 16 MB

// entry is a line in the query log of a Prometheus, as far as it is needed.
type entry struct {
	Time   time.Time `json:"time"`
	TS     time.Time `json:"ts"` // the time in Prometheus 2
	Error  string    `json:"error"`
	Params struct {
		Query string `json:"query"`
	} `json:"params"`
	HTTPRequest *struct {
		Path string `json:"path"`
	} `json:"httpRequest"` // missing if a rule ran the query
}

// ReadFiles reads query logs that a Prometheus has written (query_log_file),
// from start on. A file can also have other lines, for example if it is a copy
// of everything that Prometheus printed.
func ReadFiles(files []io.Reader, start time.Time) (Log, error) {
	all := collector{queries: map[string]*Query{}}
	for _, file := range files {
		scanner := bufio.NewScanner(file)
		scanner.Buffer(nil, maxLine)
		for scanner.Scan() {
			var e entry
			text := scanner.Text()
			if !strings.HasPrefix(text, "{") || !strings.Contains(text, `"params"`) {
				continue
			}
			if err := json.Unmarshal([]byte(text), &e); err != nil {
				all.unreadable++ // probably cut off
				continue
			}
			if e.Time.IsZero() {
				e.Time = e.TS
			}
			if e.HTTPRequest == nil || e.Time.Before(start) {
				continue
			}
			status := "success"
			if e.Error != "" {
				status = "failed"
			}
			all.add([]line{{time: e.Time, text: status + " " + e.HTTPRequest.Path + " " + e.Params.Query}})
		}
		if err := scanner.Err(); err != nil {
			if errors.Is(err, bufio.ErrTooLong) {
				return Log{}, fmt.Errorf("a line has more than %d MB", maxLine>>20)
			}
			return Log{}, err
		}
	}
	return all.log(), nil
}
