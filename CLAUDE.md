# seriesprune

A read-only command line program that finds metrics and labels nobody uses in
Prometheus or Grafana Mimir, and generates config that removes them. Written in Go.

Read before changing code:
- `ARCHITECTURE.md`: how it works, the traps that were found, and a reading order.
- `CONTRIBUTING.md`: setup, tests, pull requests.
- `README.md`: what users see. Update it when an option or the output changes.

## Commands

```sh
make build             # -> bin/seriesprune
make lint              # golangci-lint; "make fmt" fixes the formatting
make test              # unit and golden tests, no network needed
make tidy              # fails if go.mod or go.sum are not tidy; CI checks this too
make test-collector    # generated config in a real OpenTelemetry Collector (downloads it once, 100 MB)

go test ./internal/promql -run 'TestAnalyze' -v     # one package, one test
go test ./internal/recommend -update                # rewrite golden files, then read the git diff
```

Run `make lint test tidy` before saying that something is done, and
`make test-collector` too after a change in `internal/generate/otel`. Say what
really ran. If a check was skipped, say so.

`make testbed-up` creates a whole Kubernetes cluster with Mimir, Prometheus, Loki
and Grafana (5 GB of disk, 3 GB of memory). Ask before starting it. How to use
it: `testbed/README.md`.

A quick try without any server:

```sh
./bin/seriesprune analyze --query 'sum by (job) (rate(http_requests_total[5m]))'
```

## Layout

```
cmd/seriesprune/              the commands analyze, recommend, generate
internal/promql/              which metrics and labels does a query need?
internal/source/httpapi/      HTTP client shared by all sources; can only send GET
internal/source/grafana/      dashboards and alert rules
internal/source/ruler/        rules of Mimir or Prometheus
internal/source/cardinality/  number of series per metric
internal/source/querylog/     queries that were really run, from Loki or a file
internal/source/promapi/      labels, types and counts
internal/usage/               who uses which metric and label
internal/recommend/           what can be removed, and the report
internal/generate/            config for the collector (otel) and for Prometheus (promop)
internal/deliver/             puts the config into the user's own file (--write)
testbed/                      local cluster for trying things for real
```

## Rules

- **When unsure, report more use.** A metric wrongly called used costs some
  savings. A metric wrongly called unused breaks somebody's dashboard.
- **Never skip silently.** If a source can't be read, fail. If a query can't be
  understood, warn.
- **Read-only.** Never write to Grafana, Mimir, Prometheus or Loki. All requests go
  through `internal/source/httpapi`. The only file that is changed is the one given
  with `--write`.
- **Secrets** come from environment variables or files. They are never in flags,
  output, errors or fixtures. Label values stay out of reports and errors too.
- **TLS** is always verified.
- **Licence:** the code is Apache-2.0. Don't copy code from grafana/mimir, which is
  AGPL-3.0 and includes mimirtool; work from the public HTTP APIs. New dependencies
  must be Apache-2.0, MIT or BSD, and need a good reason.
- **Test data** is made up, or comes from public dashboards. Never use real host
  names, dashboards or configs of a company.
- **Don't guess what an API or the collector does.** Try it on the testbed or in
  `make test-collector`, and say so if you couldn't.

## Style

- Simple Go, easy to read for somebody new to it. Comments say *why*.
- Plain, short English in comments, messages and docs.
- Tests are table-driven, with the standard `testing` package only. A bug fix comes
  with a test that fails without it.
- Errors say what the user can do, for example which option to check.

## Git

- One topic per pull request, small commits: `feat: ...`, `fix: ...`, `docs: ...`.
- Every commit is signed off (`git commit -s`), see `CONTRIBUTING.md`.
- GitHub Actions are pinned to a commit SHA, with the version in a comment.
