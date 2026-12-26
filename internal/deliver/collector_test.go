package deliver

import (
	"strings"
	"testing"
)

var own = []string{"filter/x", "transform/x"}

func build(map[string]any) (Processors, error) {
	return Processors{Names: own, YAML: headerMark + " today\nfilter/x:\n  a: 1\ntransform/x:\n  b:\n    - |-\n      c\n"}, nil
}

func TestAddProcessors(t *testing.T) {
	tests := []struct{ name, before, after string }{
		{
			name: "whole file, comments and formatting stay",
			before: `# My collector
processors:
    # keeps memory low
    memory_limiter: {check_interval:   1s}   # why not

    batch: {}
service:
    pipelines:
        metrics:
            receivers: [ prometheus ]
            processors: [ memory_limiter,  batch ] # order matters
        traces:
            receivers: [otlp]
            processors: [batch]
`,
			after: `# My collector
processors:
    # Made by seriesprune today
    filter/x:
      a: 1
    transform/x:
      b:
        - |-
          c
    # keeps memory low
    memory_limiter: {check_interval:   1s}   # why not

    batch: {}
service:
    pipelines:
        metrics:
            receivers: [ prometheus ]
            processors: [ memory_limiter,  filter/x, transform/x, batch ] # order matters
        traces:
            receivers: [otlp]
            processors: [batch]
`,
		},
		{
			name: "second document, one name per line, no batch, no settings",
			before: `kind: Namespace
---
kind: OpenTelemetryCollector
spec:
  config:
    service:
      pipelines:
        metrics/a:
          receivers:
          - prometheus/b
          processors:
          - memory_limiter`,
			after: `kind: Namespace
---
kind: OpenTelemetryCollector
spec:
  config:
    processors:
      # Made by seriesprune today
      filter/x:
        a: 1
      transform/x:
        b:
          - |-
            c
    service:
      pipelines:
        metrics/a:
          receivers:
          - prometheus/b
          processors:
          - memory_limiter
          - filter/x
          - transform/x`,
		},
		{
			name: "text in a ConfigMap, comment above batch, empty settings",
			before: `kind: ConfigMap
data:
  relay.yaml: |

    processors: {}

    service:
      pipelines:
        metrics:
          receivers: [prometheus]
          processors:
            - "memory_limiter"
            # last
            - batch
  other: 1
`,
			after: `kind: ConfigMap
data:
  relay.yaml: |

    processors:
      # Made by seriesprune today
      filter/x:
        a: 1
      transform/x:
        b:
          - |-
            c

    service:
      pipelines:
        metrics:
          receivers: [prometheus]
          processors:
            - "memory_limiter"
            - filter/x
            - transform/x
            # last
            - batch
  other: 1
`,
		},
		{
			name: "replaces an earlier run, also in the wrong order",
			before: `config:
  processors:
    batch:
    # Made by seriesprune before
    filter/x:
      old: |-
        1

        2
    # mine
    resource: {}
  service:
    pipelines:
      metrics: {receivers: [prometheus], processors: ["č", transform/x, "filter/x", 'batch/2']}
      metrics/2:
        receivers: [prometheus]
        processors:
          - transform/x
          - filter/x
`,
			after: `config:
  processors:
    # Made by seriesprune today
    filter/x:
      a: 1
    transform/x:
      b:
        - |-
          c
    batch:
    # mine
    resource: {}
  service:
    pipelines:
      metrics: {receivers: [prometheus], processors: ["č", filter/x, transform/x, 'batch/2']}
      metrics/2:
        receivers: [prometheus]
        processors:
          - filter/x
          - transform/x
`,
		},
		{
			name: "list over several lines, two configs, one doesn't scrape",
			before: `- config:
    processors:
    service: {pipelines: {metrics: {receivers: [otlp], processors: [batch]}}}
- config:
    processors:
    service:
      pipelines:
        metrics:
          receivers: &r [prometheus]
          processors: [
            a, # one
            batch,
          ]
        metrics/2: {receivers: *r, processors: []}
`,
			after: `- config:
    processors:
    service: {pipelines: {metrics: {receivers: [otlp], processors: [batch]}}}
- config:
    processors:
      # Made by seriesprune today
      filter/x:
        a: 1
      transform/x:
        b:
          - |-
            c
    service:
      pipelines:
        metrics:
          receivers: &r [prometheus]
          processors: [
            a, # one
            filter/x, transform/x, batch,
          ]
        metrics/2: {receivers: *r, processors: [filter/x, transform/x]}
`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, places, err := AddProcessors([]byte(tt.before), own, build)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.after {
				t.Errorf("got:\n%s\nwant:\n%s", got, tt.after)
			}
			if len(places) == 0 {
				t.Error("no places")
			}
			again, _, err := AddProcessors(got, own, build)
			if err != nil || string(again) != string(got) {
				t.Errorf("a second run changes the file again (%v):\n%s", err, again)
			}
			// Files from Windows stay that way.
			crlf := func(text string) string { return strings.ReplaceAll(text, "\n", "\r\n") }
			if got, _, err := AddProcessors([]byte(crlf(tt.before)), own, build); err != nil || string(got) != crlf(tt.after) {
				t.Errorf("with \\r\\n (%v):\n%s", err, got)
			}
		})
	}
}

func TestAddProcessorsRefuses(t *testing.T) {
	pipeline := func(processors string) string {
		return "service:\n  pipelines:\n    metrics:\n      receivers: [prometheus]\n" + processors
	}
	tests := []struct{ name, file, want string }{
		{"no config", "a: 1", "no collector config"},
		{"Helm template", "{{- if .Values.a }}\na: 1\n{{- end }}", "not valid YAML"},
		{"doesn't scrape", "service: {pipelines: {metrics: {receivers: [otlp], processors: [batch]}}}", "no metrics pipeline here has a prometheus receiver"},
		{"no list", pipeline(""), "metrics: the pipeline has no list"},
		{"shared list", "p: &p [batch]\n" + pipeline("      processors: *p\n"), "shared"},
		{"list used elsewhere", pipeline("      processors: &p [batch]\n    traces: {processors: *p}\n"), "shared"},
		{"settings in one line", "processors: {batch: {}}\n" + pipeline("      processors: [batch]\n"), "written in one line"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _, err := AddProcessors([]byte(tt.file), own, build)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got %v, want %q\n%s", err, tt.want, got)
			}
		})
	}
}
