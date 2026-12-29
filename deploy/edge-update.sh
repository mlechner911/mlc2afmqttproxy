#!/bin/sh
# Bringt Proxy und Bridge in /opt/mlc-edge/bin auf eine veröffentlichte Version.
#   deploy/edge-update.sh 1.5.2
# Prüft die Prüfsumme, startet neu und spielt die alten Programme zurück, wenn
# der Proxy danach nicht mit der neuen Version läuft und sein Ziel erreicht.
set -eu
v=${1:?Aufruf: deploy/edge-update.sh <Version>}
bin=${EDGE_BIN:-/opt/mlc-edge/bin}
status=${EDGE_STATUS:-http://127.0.0.1:8097/api/v1/status}
case "$(uname -m)" in x86_64) arch=amd64 ;; aarch64) arch=arm64 ;; *) echo "unbekannter Prozessor" >&2; exit 1 ;; esac
n=mlc-edge-proxy-$v-linux-$arch
url=https://github.com/mlechner911/mlc2afmqttproxy/releases/download/v$v
t=$(mktemp -d); trap 'rm -rf "$t"' EXIT
curl -fsSL -o "$t/$n.tar.gz" "$url/$n.tar.gz"
curl -fsSL -o "$t/SHA256SUMS" "$url/SHA256SUMS"
(cd "$t" && grep " $n.tar.gz\$" SHA256SUMS | sha256sum -c --quiet -)
tar -C "$t" -xzf "$t/$n.tar.gz"
"$t/$n/mlc-edge-proxy" --version; "$t/$n/mqttbridge" -version

healthy() {
  i=0
  while [ $i -lt 30 ]; do
    s=$(curl -fs -m 2 "$status" || true)
    case "$s" in *"\"version\":\"$v\""*'"upstream_connected":true'*) return 0 ;; esac
    i=$((i+1)); sleep 1
  done
  return 1
}
cp "$bin/mlc-edge-proxy" "$bin/mqttbridge" "$t/"
put() { sudo install -m 755 "$1/mlc-edge-proxy" "$1/mqttbridge" "$bin/"; sudo systemctl restart mlc-edge-proxy mlc-mqttbridge; }
put "$t/$n"
if healthy; then echo "✓ $v läuft und ist verbunden"; else
  echo "✗ $v läuft nicht richtig, spiele die alten Programme zurück" >&2
  put "$t"; exit 1
fi
