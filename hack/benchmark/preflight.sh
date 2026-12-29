#!/usr/bin/env bash
# Check a benchmark run can start, before anything is applied to seeder.
# Env: IMAGE_URL VERSION SEEDER_NAMESPACE INVENTORY SEEDER_KUBECONFIG
# Prints IMAGE_URL=<url without trailing /> for $GITHUB_ENV. Fails when the ISO
# is missing (listing the available version dirs) or the inventory is in use.
set -euo pipefail

: "${IMAGE_URL:?}" "${VERSION:?}" "${SEEDER_NAMESPACE:?}" "${INVENTORY:?}" "${SEEDER_KUBECONFIG:?}"

# seeder joins "<imageURL>/<version>/...", so a trailing / gives "iso//v..."
url="${IMAGE_URL%/}"
iso="$url/$VERSION/harvester-$VERSION-amd64.iso"
if ! curl -fsI "$iso" >/dev/null; then
	dirs="$(curl -fs "$url/" | grep -o 'href="[^"/?]*/"' | sed 's/^href="//; s/\/"$//' | sort -u | paste -sd' ' || true)"
	echo "ISO not found: $iso" >&2
	echo "available: ${dirs:-<cannot list $url/>}" >&2
	exit 1
fi

users="$(kubectl --kubeconfig "$SEEDER_KUBECONFIG" -n "$SEEDER_NAMESPACE" \
	get clusters.metal.harvesterhci.io -o json |
	jq -r --arg inv "$INVENTORY" \
		'.items[] | select(any(.spec.nodes[]?; .inventoryReference.name == $inv)) | .metadata.name')"
if [[ -n "$users" ]]; then
	echo "inventory $INVENTORY is used by Cluster(s) in $SEEDER_NAMESPACE: $users" >&2
	exit 1
fi

echo "IMAGE_URL=$url"
