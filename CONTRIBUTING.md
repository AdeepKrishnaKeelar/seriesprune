# Contributing

Thank you for looking. You don't need to know Mimir, Kubernetes or much Go to
start: most of the program can be built and tested without any server.

## Find something to do

- [Good first issues](https://github.com/djordjelakicevic/seriesprune/issues?q=is%3Aissue+is%3Aopen+label%3A%22good+first+issue%22)
  say which files to look at and when they are done. Leave a comment that you are
  working on one, so that nobody does it twice.
- For anything bigger, please open an issue first, so that no work is wasted.
- Bug reports help as much as code, above all "it called this metric unused, but
  this query uses it".
- Questions are welcome in the issues or in
  [Discussions](https://github.com/djordjelakicevic/seriesprune/discussions).

## Set up

You need Go (the version in `go.mod`, or newer), `make`, a C compiler for the race
detector, and [golangci-lint](https://golangci-lint.run/docs/welcome/install/) in the
version that the `Makefile` names.

```sh
git clone https://github.com/djordjelakicevic/seriesprune
cd seriesprune
make build test
./bin/seriesprune analyze --query 'sum by (job) (rate(http_requests_total[5m]))'
```

[`ARCHITECTURE.md`](ARCHITECTURE.md) explains how the program works and in which
order to read the code. [`CLAUDE.md`](CLAUDE.md) has the same rules as this file,
in short, for people who work with an AI assistant.

## Test

| What | Command | Needs |
| --- | --- | --- |
| Everything fast | `make test` | nothing |
| One test | `go test ./internal/promql -run TestAnalyze -v` | nothing |
| Style and common mistakes | `make lint`, and `make fmt` to fix the formatting | golangci-lint |
| `go.mod` is tidy | `make tidy` | committed `go.mod` and `go.sum` |
| Generated config in a real OpenTelemetry Collector | `make test-collector` | downloads 100 MB once; tried on Linux |
| Everything for real | the [testbed](testbed/README.md) | Docker, kind, kubectl, helm, 5 GB of disk |

- Most tests are tables: one line per case. To add a case, add a line.
- Some tests compare with an example file in `testdata/`. If your change is meant to
  change it, run the test with `-update` and check the difference with `git diff`:

  ```sh
  go test ./internal/recommend -update && git diff
  ```
- Tests never use the network. Servers are played by `httptest`; see
  `cmd/seriesprune/analyze_test.go`.

## Open a pull request

1. One topic per pull request, with a test. Update the README if an option or the
   output changes.
2. Run `make lint test tidy`, and `make test-collector` after a change in
   `internal/generate/otel`. CI runs the same.
3. Start the title with `feat:`, `fix:` or `docs:`.
4. Sign off every commit. This project uses the
   [Developer Certificate of Origin](https://developercertificate.org/) instead of a
   CLA: with the line `Signed-off-by` you say that you may contribute this code.

   ```sh
   git commit -s -m "feat: ..."
   ```

You may use an AI assistant. You are still the author: understand the change, and
test it yourself.

## Rules that are not up for debate

- Read-only against Grafana, Mimir, Prometheus and Loki. The only thing that is
  written is the file given with `--write`.
- When unsure, report more use. A metric that is wrongly called unused breaks
  somebody's dashboard.
- No secrets in config, fixtures, logs or error messages.
- No code copied from grafana/mimir (mimirtool is AGPL-3.0). Reimplement from the public HTTP APIs.
- New dependencies must be Apache-2.0, MIT or BSD (`make licenses`).
- Fixtures are synthetic or come from public mixins. No real hostnames, dashboards or configs.

Security problems: please see [`SECURITY.md`](SECURITY.md), not the issues.
