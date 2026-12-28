# How seriesprune works

Start here to understand the code. For what the program does and its options, see
the [README](README.md); for setting it up and testing, [CONTRIBUTING](CONTRIBUTING.md).

- [The whole program](#the-whole-program)
- [What happens when you run it](#what-happens-when-you-run-it)
- [Things that could go wrong silently, and what we do](#things-that-could-go-wrong-silently-and-what-we-do)
- [How a metric ends up as "nothing"](#how-a-metric-ends-up-as-nothing)
- [How recommend decides](#how-recommend-decides)
- [How generate works](#how-generate-works)
- [How a query is analyzed](#how-a-query-is-analyzed)
- [Read the code](#read-the-code)

## The idea

Mimir's cost grows with the number of **series**. Many metrics and labels are
collected but never looked at. seriesprune finds them by comparing two things:

- **what exists**: every metric and label in Mimir, and how many series it costs;
- **what is used**: every metric and label that a dashboard, rule or person queries.

Whatever exists but is not used can go. seriesprune writes the config that
drops it, and you decide whether to apply it.

## The whole program

```mermaid
flowchart LR
  subgraph reads["Where it reads (read-only)"]
    D[Grafana dashboards and alerts]
    R[Rules]
    Q[Query logs]
    S[Series counts]
  end
  subgraph core["What it works out"]
    P["<b>promql</b><br>which metrics and labels<br>does this query need?"]
    U["<b>usage</b><br>used by whom,<br>costs how much"]
    C["<b>recommend</b><br>drop metric,<br>remove label"]
  end
  subgraph out["What you get"]
    O[Report]
    G["<b>generate</b><br>config for the collector<br>or Prometheus"]
    F["<b>deliver</b><br>into your own file"]
  end
  D --> P
  R --> P
  Q --> P
  P --> U
  S --> U
  U --> C
  C --> O
  O --> G
  G --> F
```

Rules, series counts and query logs come from Mimir, a Prometheus **or** Thanos. `cmd/seriesprune/server.go` is the
only place that knows which one; the rest of the program doesn't care:

| | Mimir (`--mimir-url`) | Prometheus (`--prometheus-url`) | Thanos (`--thanos-url`) |
| --- | --- | --- | --- |
| rules | `config/v1/rules`, the stored ones | `api/v1/rules`, the running ones (it has no others) | the same, for all servers behind it |
| series counts | cardinality API | `count by (__name__) (...)`, up to 500 metrics per query | the same, in every replica (`dedup=false`) |
| query log | Loki | a file (`--query-log`), or Loki | the log of the query frontend, from Loki |
| our own queries in that log | known by our name (user agent) | known by the comment `# seriesprune` at their end | the same |

| Box | Folder |
| --- | --- |
| command line | `cmd/seriesprune/` |
| promql | `internal/promql/` |
| Grafana, rules | `internal/source/grafana/`, `internal/source/ruler/` |
| shared HTTP client, can only send `GET` | `internal/source/httpapi/` |
| query logs, series counts | `internal/source/querylog/`, `internal/source/cardinality/` |
| questions about metrics: labels, types, counts | `internal/source/promapi/` |
| usage: who uses what, and what nobody uses | `internal/usage/` |
| recommend: what to remove, why, what it saves | `internal/recommend/` |
| generate: config for the OTel Collector, for ServiceMonitors, or for `prometheus.yml` | `internal/generate/otel/`, `internal/generate/promop/` |
| deliver: changes the user's collector file. Doesn't commit | `internal/deliver/` |

## What happens when you run it

```
./bin/seriesprune analyze --grafana-url ... --mimir-url ... --tenant demo --loki-url ... --loki-selector ...
```

```
 main()                  cmd/seriesprune/main.go       starts, prints errors, sets the exit code
   |
 rootCommand()           cmd/seriesprune/root.go       knows the commands, picks "analyze"
   |
 analyze()               cmd/seriesprune/analyze.go    prints the result of readSources()
   |
 readSources()           cmd/seriesprune/sources.go    asks each source; recommend uses it too
   |
   |-- addGrafana()
   |     |-- client.Dashboards()   internal/source/grafana/grafana.go   lists and downloads, 8 at a time
   |     |     '-- extract()       internal/source/grafana/extract.go   finds the queries in the JSON
   |     |-- promql.AnalyzeDashboard()   internal/promql/               what does this query need?
   |     |-- model.Add()           internal/usage/usage.go              remembers who uses what
   |     '-- client.Alerts()       internal/source/grafana/alerts.go    alert rules stored in Grafana
   |
   |-- addServer()                 Mimir, Prometheus or Thanos, see cmd/seriesprune/server.go
   |                               rules, with internal/source/ruler/ruler.go
   |                               series counts, with internal/source/cardinality/cardinality.go
   |     |-- warnCopies()          Prometheus only: is it used from places that we can't see?
   |     '-- addThanos()           Thanos only: do all servers behind it answer? which labels does it add?
   |-- addQueryLog()               queries that were run, with internal/source/querylog/
   |                               querylog.go reads Loki, file.go reads a file
   |                               promql.Shape() tells dashboard queries from others
   |-- resolveUnnamed()            {job="api"} -> asks the server which metrics that job has
   |
   back in analyze():
   |-- model.Metrics(names)        joins it all: use of every metric that Mimir has
   |-- reportUnused()              the summary line and the warnings
   '-- printTable()                one line per metric, most series first
       printUnused()               with --unused: only those that nothing uses
```

## Things that could go wrong silently, and what we do

A missed query could make a needed metric look unused. Found on the testbed:

| Trap | What we do |
| --- | --- |
| Grafana hides dashboards the token may not see, without saying so | can't be detected; every run prints a reminder, and the query log shows use by hidden dashboards |
| Shared "library" panels are not inside the dashboard, only a reference | downloaded separately |
| Mimir's list of *running* rules is empty until they are loaded | we read the *stored* rules |
| A dashboard fails to download | the whole run fails |
| A query can't be parsed | a warning; every metric whose name appears in its text counts as used |
| A query reads metrics without naming them: `{job="api"}` | we ask Mimir which metrics that are, and they count as used |
| A query can read any metric: `{__name__=~".+"}`, or a variable that holds the metric name | `analyze` prints a warning. `recommend` recommends nothing until you have looked at it (`--ignore-unnamed "title"`) |
| Our own count queries end up in the query log, and would look like use next time | Mimir logs our name `seriesprune`; for Prometheus and Thanos, every query ends with the comment `# seriesprune`. Those lines are left out |
| `mimirtool analyze` counts the series of every metric, so afterwards every metric is in the query log | it marks its queries with the label `__ignore_usage__`. A query in which every selector has that mark is left out, and the number of them is shown (`internal/promql/ignored.go`) |
| A Prometheus sends its metrics on, or Thanos or another Prometheus reads from it | a warning. What is used there can't be seen |
| Somebody gives a Mimir or a Thanos to `--prometheus-url`: their list of running rules can be incomplete | we ask the server what it is, and stop |
| A server behind Thanos hangs: Thanos answers 200, leaves its data out and adds a warning | queries ask for `partial_response=false`, which makes it an error. For rules that doesn't exist, so a warning there is an error |
| A server behind Thanos is gone: its rules are missing without any warning | `/api/v1/stores` shows it for a while (seen with 0.42.5: less than a minute), and we stop. After that nothing shows it, so every run prints how many servers there are, and warns if there is no Ruler |
| Thanos shows replicas as one, and adds external labels that are not there when metrics are scraped | we count every replica, and never recommend those labels |
| Rules run queries too, and Prometheus logs them | those lines are left out, the rules are known already |
| Adding up series changes the result of `max`, `avg`, `count` or `x > 5` | such metrics keep all their labels |
| `label_values(job)` lists a label of all metrics together | that label is never recommended for removal |
| Only some of the sources are given | a warning for each missing one |
| Mimir lists at most 500 metrics per request | we ask in groups; an incomplete answer is an error |
| Loki returns at most 5,000 lines per request | we ask for page after page, and count each line once |
| The query log is shorter than 30 days | a warning; metrics from a monthly report could be missing |
| A metric of a job that runs once a year looks unused | the owner names it with `--keep`; it is then left alone, labels included. A part of a histogram that is kept counts as still used, otherwise the config would drop the whole histogram (`internal/recommend/keep.go`) |
| The query log was rotated, and only our own queries are left | counts as an empty log: the whole run fails |
| Nothing is found in the log, for example because of a wrong selector | the whole run fails |

## How a metric ends up as "nothing"

For every metric in Mimir, we look for queries that read it. An example:

| Metric in Mimir | Use that was found | Result |
| --- | --- | --- |
| `node_load1` | dashboard "Nodes" asks for `node_load1` | used |
| `node_cpu_seconds_total` | a rule asks for `{__name__=~"node_(cpu\|disk).*"}` | used |
| `node_disk_io_now` | the same rule: its pattern fits this name too | used |
| `go_threads` | none | `nothing` |
| every metric | the smoke check asks for `{__name__=~".+"}` | doesn't count, only a warning |

One query with a pattern can use many metrics, so the same rule appears in two rows.

The last row matters: a query for *everything* would otherwise make every metric look
used, and nothing could ever be dropped.

**Reading the USED BY column**

| Text | Meaning |
| --- | --- |
| `3 dashboards, 2 rules` | their queries name this metric, or a pattern that fits it |
| `other queries` | in the query log, but in no dashboard, rule or alert: typed in Explore, sent by a script, or from a dashboard that was changed or deleted |
| `nothing` | not found in anything that was read |

Mimir logs an open dashboard's queries too. To recognize them we compare **shapes**: the
query without label values, time ranges and numbers.

```
 in the dashboard   rate(x{job="$job"}[$__rate_interval])  --+
                                                             +--> rate(x{job=""}[1m])   same shape
 in Mimir's log     rate(x{job="api"}[1m0s])               --+
```

If somebody types exactly a dashboard's query, it counts as the dashboard's. That is
harmless: the metric is used either way.

## How recommend decides

```
 ./bin/seriesprune recommend ...      cmd/seriesprune/recommend.go
   |-- readSources()                  the same as for analyze
   |-- recommend.Build()              internal/recommend/recommend.go
   |     |-- a query can read any metric?  -> stop, name the dashboard
   |     |-- addUnusedRules()         unused metrics made by a rule: remove the rule
   |     |-- addUnusedMetrics()       other unused metrics: drop them
   |     '-- addLabels()              internal/recommend/labels.go: metrics in use, with labels nobody needs
   '-- Markdown() or JSON             internal/recommend/markdown.go
```

**A metric that nothing uses** goes to one of three lists:

| Made by | Example | Recommendation |
| --- | --- | --- |
| something that is scraped | `go_threads` | drop it |
| a recording rule | `instance:node_cpu:ratio` | remove the rule. Metrics that only this rule reads are listed too |
| Mimir, or the scrape itself | `ALERTS`, `scrape_duration_seconds` | none, only listed: it can't be dropped at scrape time |

**A label can go** if all of this is true. Example: `requests_total` with the labels
`job, instance, code, method`, and one query `sum by (instance, code) (rate(requests_total[5m]))`.

1. *No query needs it.* The query needs `instance` and `code`. Left: `job`, `method`.
2. *Adding up is harmless.* The query makes a sum, and the sum of sums is the same. With
   `max by (...)` we would stop here, because the largest single series is something else than the
   largest sum.
3. *It saves something.* We let Mimir count the series with and without the label:

```
 count(requests_total)                              12
 count(count without (method) (requests_total))      6   -> saves 6
 count(count without (method, job) (requests_total)) 6   -> job saves nothing, so it stays
```

4. *The series come from the same target* (one scraped address). Then the collector that scrapes
   it gets them together and can add them up. Series of different pods never meet in one
   collector, so those are only listed under "adding up across targets".

How do we know what a target is? The metric `up` has exactly one series per target. We look for
the smallest set of labels that still tells all `up` series apart. Usually `job, instance`; on
the testbed also `metrics_path`, because the kubelet is scraped with two paths.

5. *It is a counter or a histogram.* For anything else a sum may make no sense, so it is listed
   for you to look at.
6. *The sum would not have fallen by itself.* See the next table. We ask Mimir about the last 6
   hours; if it happened, the label is listed for you to look at.

```
 container a   100  101  102  103        container b disappears, a goes on:
 container b   900  901   -    -         the sum falls from 1002 to 102.
 sum          1000 1002  102  103        rate() thinks: restarted, so +102 new. Wrong.
```

If the whole program restarts, all series start again at 0. Then the sum falls too, but
`rate()` is right about it. The query (`fallingSums` in `labels.go`) leaves that case out.

## How generate works

```
 recommend --format json > report.json     you can delete entries that you don't want
        |
 generate report.json                      cmd/seriesprune/generate.go
   |-- --for otel-collector                internal/generate/otel/otel.go
   |     newPlan()   translates the names, because the collector sees histograms differently
   |     config()    writes the processors
   '-- --for servicemonitor, prometheus    internal/generate/promop/promop.go
         asks Mimir or Prometheus which job has which metric, then writes one list per job
```

With `--write FILE`, the collector config goes into your file (`internal/deliver/collector.go`):

```
 your file --> find()            every part that has service.pipelines, also text after "config: |"
           --> scraping()        its metrics pipelines with a prometheus receiver
           --> otel.Update()     reads what an earlier run removed, and adds the new report
                                 (internal/generate/otel/existing.go)
           --> change the lines  settings below "processors:", names before "batch"
           --> onlyOwnChanges()  is everything else in the YAML still the same? If not, write nothing
```

**Why it adds and doesn't replace:** after the first run, the dropped metrics are gone from Mimir. The second
report doesn't know them, so a new config made only from it would bring them all back.

**Which part belongs to which monitor?** The parts are sorted by the label `job`. For a ServiceMonitor that is usually
the name of the Service; for a PodMonitor it is `namespace/name of the PodMonitor`. The comment at the top of the config
says so.

**The collector config** has up to three steps, and only works in this order:

| Step | What it does |
| --- | --- |
| `filter/seriesprune` | drops unused metrics, and the "this series has ended" marks of the metrics that the next step changes |
| `transform/seriesprune` | takes the count or sum out of a histogram; removes labels and adds up |
| `filter/seriesprune-histograms` | drops the histograms whose count or sum was taken out |

**A histogram is one metric in the collector.** `x_bucket`, `x_count` and `x_sum` only come into being
on the way to Mimir. So "drop `x_bucket`, keep `x_count`" means there: make a new metric `x_count`, then drop `x`.

**What went wrong with the obvious config.** All of these were seen with the real collector:

| Trap | What we do |
| --- | --- |
| The collector only adds up series with exactly the same time. cAdvisor sends its own time for each series, so nothing is added up and the series overwrite each other | all get the current time first |
| A series ends: the collector sends a mark. Adding up can turn the whole sum into such a mark, or a count into 0 | these marks are dropped first |
| A ServiceMonitor drops only `x_count`: the collector then throws away the whole histogram | counts and sums stay if anything of the histogram is in use |
| One condition per metric name is slow: about 10 times the work for 1,400 names | one list |

`make test-collector` runs a real collector against a small fake program and compares every number
(`internal/generate/otel/collector_test.go`).

## How a query is analyzed

The parser turns the text into a tree. `walk` goes from the top down, carrying
one question: **which labels does the part above need from me?**

```
 the result on screen          needs: all labels
        |
 sum by (job) ( ... )          keeps only job       -> needs: job
        |
 rate( ...[5m] )               changes no labels    -> needs: job
        |
 http_requests_total{code=..}  filters on code      -> needs: job + code
```

So this query uses `http_requests_total` with `job` and `code`. A label like
`pod` is not needed *by this query*. If no other query needs it either, it
becomes a candidate to drop.

| Part of a query | What it means for labels |
| --- | --- |
| `x{code="500"}` | needs `code` |
| `sum by (job) (x)` | needs only `job` |
| `sum without (pod) (x)` | needs all |
| `up` on its own | needs all: the result shows every label |
| `a / b` | needs all: Prometheus matches the two sides on every label |
| `a / on (pod) b` | needs only `pod` from both |
| `a * on (pod) group_left (node) b` | copies `node` from `b` |
| `histogram_quantile(0.9, x)` | needs `le` |
| `sum by ($group) (x)` | needs all: the variable could be any label |

**The safety rule:** when unsure, report more use. Reporting too much use only
means a smaller saving. Reporting too little could break a dashboard.

**In dashboards**, `a / $x` is checked: if the variable `$x` holds a number it is a
number, otherwise it could be any metric. With `--query` we don't know the
variables, so there `$x` is taken as a number.

## Read the code

In this order, about an hour:

1. `cmd/seriesprune/main.go`: small. Starts the program and knows its version.
2. `cmd/seriesprune/root.go`: the list of commands.
3. `cmd/seriesprune/analyze.go`: a complete command. Start at `analyze`.
4. `internal/promql/promql_test.go`: read `TestAnalyze` **before** the code. Each
   line is a query and its answer, so it shows what the package does.
5. `internal/promql/promql.go`: start at `Analyze`, then `walk`.
6. `internal/promql/variables.go`: the trickiest file. Read its top comment first.
7. `internal/source/ruler/ruler.go`: the simplest client. One request, one answer.
8. `internal/source/grafana/grafana.go`: the same idea with paging and parallel requests.
9. `internal/usage/usage.go`: collects everything into one picture. Read `TestMetrics` in
   `usage_test.go` first, then `Metrics`.
   `internal/promql/shape.go`: short; the comparison with the query log.
10. `internal/source/cardinality/cardinality.go`: asks in groups, in parallel.
11. `internal/source/querylog/querylog.go`: start at `ReadMimir`; `mimirLogQL` shows what Loki is asked.
    `file.go` is short: the query log of a Prometheus, line by line.
12. `internal/recommend/`: first `testdata/report.golden.md`, an example of every part of the
    report. Then `TestDropLabels` in `recommend_test.go`, where each line is one rule. Then
    `Build` in `recommend.go`, and last `check` in `labels.go`, the heart of the label part.
13. `internal/generate/`: first `otel/testdata/collector.golden.yaml`, an example of the config. Then
    `newPlan` in `otel/otel.go`. `TestCollectorResults` in `otel/collector_test.go` shows what goes in and
    what must come out. `promop/promop.go` is short and simple.

Then change something and see what breaks: in `walkAggregate`, replace
`inner = need{names: e.Grouping}` with `inner = n`, run `make test`, read the
failures, and undo it with `git restore internal/promql/promql.go`.

## Try it

```sh
make build
./bin/seriesprune --help
./bin/seriesprune analyze -q 'topk(5, node_load1)'
./bin/seriesprune analyze -q 'sum by (pod) (a)' -q 'sum by (job) (a / b)'
```

For real dashboards and rules, use the [testbed](testbed/README.md).

Paste queries from your favourite public dashboard and check whether you agree
with the answer. A wrong answer is a valuable bug report.
