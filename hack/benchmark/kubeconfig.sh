#!/usr/bin/env bash
# Build an admin kubeconfig for a seeder-installed cluster, the way seeder does
# (pkg/util/client.go GenerateKubeConfig): fetch the RKE2 CAs from
# https://<clusterAddress>:9345/v1-rke2/server-bootstrap with the Cluster token,
# then sign a client cert (O=system:masters, CN=admin) with the client CA.
# Usage: kubeconfig.sh <cluster-name> <out-file>
# Env: SEEDER_NAMESPACE SEEDER_KUBECONFIG CERT_DAYS (cert lifetime, default 7)
set -euo pipefail

name="$1"
out="$2"
: "${SEEDER_NAMESPACE:?}" "${SEEDER_KUBECONFIG:?}"
days="${CERT_DAYS:-7}"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp" "$out.tmp"' EXIT
umask 077

kubectl --kubeconfig "$SEEDER_KUBECONFIG" -n "$SEEDER_NAMESPACE" \
	get clusters.metal.harvesterhci.io "$name" -o json >"$tmp/cluster.json"
addr="$(jq -r '.status.clusterAddress // ""' "$tmp/cluster.json")"
token="$(jq -r '.status.token // ""' "$tmp/cluster.json")"
[[ -n "$addr" ]] || { echo "Cluster $name has no status.clusterAddress" >&2; exit 1; }
[[ -n "$token" ]] || { echo "Cluster $name has no status.token" >&2; exit 1; }

url="https://$addr:9345/v1-rke2/server-bootstrap"
if ! curl -fsSk --max-time 10 -u "server:$token" "$url" >"$tmp/bootstrap.json" 2>"$tmp/curl.err"; then
	err="$(<"$tmp/curl.err")"
	echo "fetching $url failed: ${err//"$token"/***}" >&2
	exit 1
fi
for f in ServerCA ClientCA ClientCAKey; do
	jq -er ".$f.Content" "$tmp/bootstrap.json" | base64 -d >"$tmp/$f" ||
		{ echo "server-bootstrap response has no $f" >&2; exit 1; }
done

openssl req -new -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes \
	-subj "/O=system:masters/CN=admin" -keyout "$tmp/admin.key" -out "$tmp/admin.csr" 2>/dev/null
openssl x509 -req -in "$tmp/admin.csr" -CA "$tmp/ClientCA" -CAkey "$tmp/ClientCAKey" \
	-CAcreateserial -CAserial "$tmp/ca.srl" -days "$days" \
	-extfile <(echo extendedKeyUsage=clientAuth) -out "$tmp/admin.crt" 2>/dev/null

cat >"$out.tmp" <<EOF
apiVersion: v1
kind: Config
clusters:
  - name: $name
    cluster:
      server: https://$addr:6443
      certificate-authority-data: $(base64 -w0 "$tmp/ServerCA")
users:
  - name: admin
    user:
      client-certificate-data: $(base64 -w0 "$tmp/admin.crt")
      client-key-data: $(base64 -w0 "$tmp/admin.key")
contexts:
  - name: $name
    context:
      cluster: $name
      user: admin
current-context: $name
EOF
mv "$out.tmp" "$out"
