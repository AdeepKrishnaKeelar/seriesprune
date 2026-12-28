#!/usr/bin/env bash
# Add Thanos to the running testbed, or remove it again: thanos.sh [up|down].
# Prometheus starts again in both cases, and loses what it has stored.
set -euo pipefail
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

require kubectl helm envsubst
require_running

wait_for_prometheus() {
  # The operator changes the StatefulSet a moment after helm is done.
  for _ in $(seq 60); do
    [[ "$(kubectl -n monitoring get statefulset prometheus-prometheus-prometheus -o jsonpath='{.spec.replicas}')" == "$1" ]] && break
    sleep 2
  done
  kubectl -n monitoring rollout status statefulset/prometheus-prometheus-prometheus --timeout=10m
}

case "${1:-up}" in
  up)
    overlay="$STATE_DIR/prometheus-thanos.yaml"
    render "$TESTBED_DIR/values/prometheus-thanos.yaml" >"$overlay"
    helm_install prometheus monitoring "$CHART_KUBE_PROMETHEUS" prometheus.yaml --values "$overlay"
    wait_for_prometheus 2
    log "thanos ($THANOS_IMAGE)"
    render "$TESTBED_DIR/manifests/thanos.yaml" | kubectl apply -f -
    for name in query query-frontend rule; do
      kubectl -n thanos rollout status "deployment/$name" --timeout=5m
    done
    ;;
  down)
    kubectl delete namespace thanos --ignore-not-found
    helm_install prometheus monitoring "$CHART_KUBE_PROMETHEUS" prometheus.yaml
    wait_for_prometheus 1
    ;;
  *) die "usage: thanos.sh [up|down]" ;;
esac
