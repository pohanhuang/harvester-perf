#!/usr/bin/env bash
# Lay out run-suites.sh output as append-only run directories in a results checkout:
#   <results>/runs/<VERSION>/<suite>/<YYYYMMDDTHHMMSSZ>-<RUN_ID>/{result.json,meta.json}
# Usage: publish.sh <out-dir> <results-checkout>
# Env: VERSION IMAGE_URL HVPERF_COMMIT CLUSTER_NAME INVENTORY NODE_COUNT RUN_URL RUN_ID
# result.json is written only when hvperf printed valid JSON. Refuses to touch an
# existing run directory. Does no git operations.
set -euo pipefail

out="$1"
results="$2"
: "${VERSION:?}" "${IMAGE_URL:?}" "${HVPERF_COMMIT:?}" "${CLUSTER_NAME:?}" "${INVENTORY:?}" \
	"${NODE_COUNT:?}" "${RUN_URL:?}" "${RUN_ID:?}"

dir() { # <suite> <startedAt>
	local ts="${2//[-:]/}"
	echo "$results/runs/$VERSION/$1/$ts-$RUN_ID"
}

# check every target first so a conflict writes nothing
while IFS=$'\t' read -r suite started _ _; do
	d="$(dir "$suite" "$started")"
	if [[ -e "$d" ]]; then
		echo "refusing to overwrite existing $d" >&2
		exit 1
	fi
done <"$out/runs.tsv"

while IFS=$'\t' read -r suite started finished rc; do
	d="$(dir "$suite" "$started")"
	mkdir -p "$d"
	if jq -e . "$out/$suite.json" >/dev/null 2>&1; then
		cp "$out/$suite.json" "$d/result.json"
	fi
	jq -n \
		--arg harvesterVersion "$VERSION" \
		--arg imageURL "$IMAGE_URL" \
		--arg hvperfCommit "$HVPERF_COMMIT" \
		--arg suite "$suite" \
		--arg cluster "$CLUSTER_NAME" \
		--arg inventory "$INVENTORY" \
		--argjson nodeCount "$NODE_COUNT" \
		--arg runURL "$RUN_URL" \
		--arg startedAt "$started" \
		--arg finishedAt "$finished" \
		--argjson exitCode "$rc" \
		'{harvesterVersion: $harvesterVersion, imageURL: $imageURL, hvperfCommit: $hvperfCommit,
		  suite: $suite, cluster: $cluster, inventories: [$inventory], nodeCount: $nodeCount,
		  runURL: $runURL, startedAt: $startedAt, finishedAt: $finishedAt, exitCode: $exitCode}' \
		>"$d/meta.json"
	echo "published $d" >&2
done <"$out/runs.tsv"
