#!/usr/bin/env bash
# Wait until seeder has installed the cluster, then until Harvester is rolled out.
# Usage: wait.sh <cluster-name>
# Env: SEEDER_NAMESPACE SEEDER_KUBECONFIG TARGET_KUBECONFIG
#      INSTALL_TIMEOUT (s, default 5400) HARVESTER_TIMEOUT (s, default 1800) POLL_SECONDS (default 30)
set -euo pipefail

name="$1"
: "${SEEDER_NAMESPACE:?}" "${SEEDER_KUBECONFIG:?}" "${TARGET_KUBECONFIG:?}"
poll="${POLL_SECONDS:-30}"

deadline=$((SECONDS + ${INSTALL_TIMEOUT:-5400}))
status=""
until [[ "$status" == clusterRunning ]]; do
	if ((SECONDS >= deadline)); then
		echo "timed out waiting for Cluster $name to be clusterRunning (last status: ${status:-<none>})" >&2
		exit 1
	fi
	sleep "$poll"
	status="$(kubectl --kubeconfig "$SEEDER_KUBECONFIG" -n "$SEEDER_NAMESPACE" \
		get clusters.metal.harvesterhci.io "$name" -o jsonpath='{.status.status}' || true)"
	echo "Cluster $name: ${status:-<none>}" >&2
done

deadline=$((SECONDS + ${HARVESTER_TIMEOUT:-1800}))
until kubectl --kubeconfig "$TARGET_KUBECONFIG" -n harvester-system \
	rollout status deploy/harvester --timeout=60s >&2; do
	if ((SECONDS >= deadline)); then
		echo "timed out waiting for deploy/harvester via TARGET_KUBECONFIG=$TARGET_KUBECONFIG;" \
			"is it still valid for the reinstalled cluster?" >&2
		exit 1
	fi
	sleep "$poll"
done
