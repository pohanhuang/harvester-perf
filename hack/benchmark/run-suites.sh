#!/usr/bin/env bash
# Run each hvperf suite in its own `hvperf run` (exclusive suites cannot share one).
# Usage: run-suites.sh <out-dir> <suites-csv>
# Env: HVPERF (binary), TARGET_KUBECONFIG, CONFIG (optional hvperf --config file).
# Writes <out-dir>/<suite>.json and appends
# "<suite>\t<startedAt>\t<finishedAt>\t<exitCode>" to <out-dir>/runs.tsv.
# Always exits 0: a failed suite is recorded, not fatal.
set -euo pipefail

out="$1"
suites="$2"
: "${HVPERF:?}" "${TARGET_KUBECONFIG:?}"
mkdir -p "$out"

IFS=, read -ra list <<<"$suites"
for s in "${list[@]}"; do
	s="${s//[[:space:]]/}"
	[[ -n "$s" ]] || continue
	args=(run "$s" -o json --kubeconfig "$TARGET_KUBECONFIG")
	[[ -n "${CONFIG:-}" ]] && args+=(--config "$CONFIG")
	started="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
	rc=0
	"$HVPERF" "${args[@]}" >"$out/$s.json" || rc=$?
	finished="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
	printf '%s\t%s\t%s\t%s\n' "$s" "$started" "$finished" "$rc" >>"$out/runs.tsv"
	echo "suite $s: exit $rc" >&2
done
