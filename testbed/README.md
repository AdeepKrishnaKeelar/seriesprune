# Testbed

A local, single-node kind cluster with Mimir (monolithic), Loki (single
binary), Grafana, the OpenTelemetry Operator with a Target Allocator, and the
Prometheus Operator with a Prometheus that scrapes the same on its own.
Public components and synthetic data only.

```sh
sudo make testbed-up # create or converge (re-runnable)
make testbed-smoke   # scraped series reach Mimir?
make testbed-status  # pods + port-forward commands
make testbed-open    # Grafana, Mimir and Prometheus on localhost, until Ctrl+C
make testbed-load    # reload example data, renew the Grafana token
make testbed-thanos  # optional: add Thanos, see below
sudo make testbed-stop # pause it, to free memory; testbed-up resumes
sudo make testbed-down # delete everything
```

Scripts use their own kubeconfig (`testbed/.state/kubeconfig`) and never touch
`~/.kube/config`. All versions are pinned in [`versions.env`](versions.env).

## Use it, step by step

You need Docker, kind, kubectl, helm, python3, 5 GB of disk and 3 GB of memory.
Leave out `sudo` if your user may use Docker without it.

1. **Start it:** `sudo make testbed-up`. The first time takes about 3 minutes, plus
   the download. If something looks wrong later, run it again.
2. **Check it:** `make testbed-status` shows the pods, and `make testbed-smoke`
   checks that metrics and query logs arrive.
3. **Open it:** `make testbed-open` prints the addresses and the password, and must
   keep running. Grafana has 33 public dashboards. Some panels stay empty, because
   there are no Windows computers here, for example.
4. **Run seriesprune against it**, in a second terminal:

   ```sh
   make build
   export GRAFANA_TOKEN_FILE=testbed/.state/grafana-token
   ./bin/seriesprune analyze --grafana-url http://localhost:3000 \
     --mimir-url http://localhost:8080/prometheus --tenant demo \
     --loki-url http://localhost:3100 --loki-tenant demo \
     --loki-selector '{k8s_namespace_name="mimir"}'
   ```

   Of about 1,800 metrics, nothing uses about 1,600. That is so many because the
   dashboards don't show Mimir's own metrics. With `recommend` instead of
   `analyze`, you get the report.
5. **The same with Prometheus** instead of Mimir:

   ```sh
   ./bin/seriesprune analyze --grafana-url http://localhost:3000 \
     --prometheus-url http://localhost:9090 \
     --loki-url http://localhost:3100 --loki-tenant demo \
     --loki-selector '{k8s_namespace_name="monitoring", k8s_container_name="prometheus"}'
   ```
6. **The same with Thanos:** `make testbed-thanos` gives Prometheus a second replica
   and puts Thanos in front of both. It needs about 500 MB of memory more, and
   Prometheus loses what it has stored. Start `make testbed-open` again and run

   ```sh
   ./bin/seriesprune analyze --grafana-url http://localhost:3000 \
     --thanos-url http://localhost:9091 \
     --loki-url http://localhost:3100 --loki-tenant demo \
     --loki-selector '{k8s_namespace_name="thanos"}'
   ```

   There is a rule that only Thanos has: with it, `go_info` is in use. The query
   log is empty until somebody queries Thanos, for example at
   <http://localhost:9091>. `make testbed-thanos-down` removes it all again.
7. **Experiment:** pick a metric from `analyze --unused`, run `count(that_metric)`
   in Grafana's *Explore*, wait a few seconds and run `analyze` again. The metric
   is now used by "other queries".
8. **Stop it:** `sudo make testbed-stop` frees the memory, `sudo make testbed-down`
   deletes everything.

## What is in it

```
ServiceMonitors --> Target Allocator --> agent collector (one per node)
                                              | OTLP
                                              v
                                         gateway collector
                                              | Prometheus remote write, tenant "demo"
                                              v
                                         Mimir <-- Grafana
                                              | its log: one line per query
                                              v
container logs --> logs collector ------> Loki

Prometheus scrapes the same targets on its own, and logs its queries too.
```

| File | What it does |
| --- | --- |
| `up.sh`, `down.sh`, `status.sh`, `open.sh`, `smoke.sh` | the `make testbed-...` commands |
| `load.sh` | loads the public dashboards and rules, and makes the read-only Grafana token |
| `thanos.sh` | adds Thanos, or removes it |
| `lib.sh` | functions that the scripts share |
| `manifests/` | Mimir, the collectors, what is scraped, Thanos |
| `values/` | Helm values for the rest |

## If something doesn't work

| Message | What to do |
| --- | --- |
| `cannot use Docker` | use `sudo` |
| `testbed is not running` | `sudo make testbed-up` |
| `port ... is already in use` | `make testbed-open` runs in another terminal, or another program uses the port |
| Mimir stops answering after an update of the testbed | restart `make testbed-open`: its connection ends when the pod is replaced |
| Grafana says that the token is wrong | `make testbed-load` makes a new one |
