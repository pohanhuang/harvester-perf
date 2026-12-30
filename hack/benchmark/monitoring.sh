#!/usr/bin/env bash
# Enable the rancher-monitoring add-on (system-footprint and vm-density need it),
# wait until it is deployed and Prometheus answers through the API server proxy
# that hvperf uses, then wait MONITORING_WARMUP so 5m rate() windows have data.
# Usage: monitoring.sh
# Env: TARGET_KUBECONFIG
#      MONITORING_TIMEOUT (s, default 1800) MONITORING_WARMUP (s, default 300) POLL_SECONDS (default 30)
set -euo pipefail

: "${TARGET_KUBECONFIG:?}"
ns=cattle-monitoring-system
addon=rancher-monitoring
poll="${POLL_SECONDS:-30}"
k=(kubectl --kubeconfig "$TARGET_KUBECONFIG" -n "$ns")

"${k[@]}" patch addons.harvesterhci.io "$addon" --type merge -p '{"spec":{"enabled":true}}' >&2

deadline=$((SECONDS + ${MONITORING_TIMEOUT:-1800}))
status=""
until [[ "$status" == AddonDeploySuccessful ]] &&
	"${k[@]}" get --raw "/api/v1/namespaces/$ns/services/rancher-monitoring-prometheus:9090/proxy/-/ready" >/dev/null 2>&1; do
	if ((SECONDS >= deadline)); then
		echo "timed out waiting for add-on $addon and Prometheus (last status: ${status:-<none>})" >&2
		exit 1
	fi
	sleep "$poll"
	status="$("${k[@]}" get addons.harvesterhci.io "$addon" -o jsonpath='{.status.status}' || true)"
	echo "Addon $addon: ${status:-<none>}" >&2
done

echo "Prometheus ready; warming up ${MONITORING_WARMUP:-300}s" >&2
sleep "${MONITORING_WARMUP:-300}"
