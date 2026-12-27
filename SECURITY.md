# Security

## Report a problem

Please **don't open an issue** for a security problem. Report it privately:
[Report a vulnerability](https://github.com/djordjelakicevic/seriesprune/security/advisories/new).

Say which version you use (`seriesprune --version`), what happens, and how to
see it. Leave out real tokens, host names and dashboards. This is a small
project: expect a first answer within a week.

Fixes go into the newest release only.

## What seriesprune promises

A report about any of these being broken is welcome:

- It only reads from Grafana, Mimir, Prometheus and Loki. All requests are `GET`.
- Tokens come from the environment or from files, and never appear in output,
  reports or error messages.
- TLS certificates are always verified, and redirects are not followed.
- Reports have names of metrics, labels, dashboards and rules, and counts, but
  no label values. The config of `generate --for servicemonitor` and
  `--for prometheus` does have the names of your jobs.
- It sends no data to anybody else.
- It writes nothing but the file given with `--write`.

## Check a download

See [Verifying a release](README.md#verifying-a-release).
