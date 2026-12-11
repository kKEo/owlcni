#!/usr/bin/env bash
# Manage the OwlCNI kind lab: up | down | reset | status.
set -euo pipefail

CLUSTER="${OWLCNI_CLUSTER:-owlcni}"
CONFIG="$(cd "$(dirname "$0")" && pwd)/kind-config.yaml"
CTX="kind-${CLUSTER}"
# Optional: pin a node image, e.g. KIND_NODE_IMAGE=kindest/node:v1.35.0
IMAGE_ARGS=()
if [[ -n "${KIND_NODE_IMAGE:-}" ]]; then IMAGE_ARGS=(--image "${KIND_NODE_IMAGE}"); fi

need() { command -v "$1" >/dev/null || { echo "lab: '$1' is not installed (see README, Prerequisites)" >&2; exit 1; }; }

exists() { kind get clusters 2>/dev/null | grep -qx "${CLUSTER}"; }

up() {
  need docker; need kind; need kubectl
  if exists; then
    echo "lab: cluster '${CLUSTER}' already exists"
  else
    # No --wait: with no CNI the nodes never become Ready, so waiting would only time out.
    # The ${A[@]+...} form keeps an empty array from tripping `set -u` on
    # bash 3.2, the version macOS ships.
    kind create cluster --name "${CLUSTER}" --config "${CONFIG}" ${IMAGE_ARGS[@]+"${IMAGE_ARGS[@]}"}
  fi
  echo "lab: waiting for all 3 nodes to register"
  n=0
  for _ in $(seq 1 60); do
    n=$(kubectl --context "${CTX}" get nodes --no-headers 2>/dev/null | wc -l | tr -d ' ')
    [[ "${n}" -ge 3 ]] && break
    sleep 2
  done
  if [[ "${n}" -lt 3 ]]; then
    echo "lab: only ${n} of 3 nodes registered after 2 minutes." >&2
    echo "lab: check that Docker has enough memory (4 GB or more), look at 'docker ps' and" >&2
    echo "lab: 'docker logs ${CLUSTER}-worker', then run 'make lab-reset' to start again." >&2
    exit 1
  fi
  status
}

down() { need kind; kind delete cluster --name "${CLUSTER}"; }

status() {
  need kubectl
  kubectl --context "${CTX}" get nodes -o wide
  echo
  echo "Why NotReady? The kubelet's own answer, per node:"
  kubectl --context "${CTX}" get nodes \
    -o custom-columns='NODE:.metadata.name,POD_CIDR:.spec.podCIDR,READY_REASON:.status.conditions[?(@.type=="Ready")].message'
}

case "${1:-}" in
  up) up ;;
  down) down ;;
  reset) down; up ;;
  status) status ;;
  *) echo "usage: $0 up|down|reset|status" >&2; exit 2 ;;
esac
