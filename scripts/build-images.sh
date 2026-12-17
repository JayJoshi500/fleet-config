#!/usr/bin/env bash
# Build the three images and load them into k3s' containerd (no registry needed).
set -euo pipefail
cd "$(dirname "$0")/.."

for c in api ui agent; do
  echo ">> building fleet-$c:local"
  docker build -f "cmd/$c/Dockerfile" -t "fleet-$c:local" .
done

if command -v k3s >/dev/null 2>&1; then
  echo ">> importing into k3s"
  docker save fleet-api:local fleet-ui:local fleet-agent:local | sudo k3s ctr images import -
else
  echo "k3s not found on this machine; images are built locally only."
fi
