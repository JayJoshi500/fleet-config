#!/usr/bin/env bash
# Apply the manifests and wait for everything to become ready.
set -euo pipefail
cd "$(dirname "$0")/.."
K="sudo k3s kubectl"
command -v k3s >/dev/null 2>&1 || K="kubectl"

$K apply -k deploy/k8s
$K -n fleet rollout status deploy/api --timeout=120s
$K -n fleet rollout status deploy/ui --timeout=120s
$K -n fleet rollout status statefulset/agent --timeout=180s
echo
echo "Ready. Open http://<this-machine's-IP>/   (or http://localhost/ on the machine itself)"
