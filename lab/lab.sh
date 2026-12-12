#!/usr/bin/env bash
# Manage the OwlCNI kind lab: up | down | reset | status | install | uninstall | observe | calls | events | state | exec.
set -euo pipefail

CLUSTER="${OWLCNI_CLUSTER:-owlcni}"
CONFIG="$(cd "$(dirname "$0")" && pwd)/kind-config.yaml"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
CONFLIST="${ROOT}/lab/10-owlcni.conflist"
CTX="kind-${CLUSTER}"
# The container tool that runs the kind nodes: podman, or docker with CONTAINER_TOOL=docker.
CT="${CONTAINER_TOOL:-podman}"
if [[ "${CT}" == "podman" ]]; then
  export KIND_EXPERIMENTAL_PROVIDER=podman
  # kind nodes need rootful containers. A podman machine (macOS) is rootless by
  # default but also offers a rootful connection, named <machine>-root.
  if [[ -z "${CONTAINER_CONNECTION:-}" ]]; then
    root_conn="$(podman system connection list --format '{{.Name}}' 2>/dev/null | grep -e '-root$' | head -1 || true)"
    if [[ -n "${root_conn}" ]]; then export CONTAINER_CONNECTION="${root_conn}"; fi
  fi
fi
# Optional: pin a node image, e.g. KIND_NODE_IMAGE=kindest/node:v1.35.0
IMAGE_ARGS=()
if [[ -n "${KIND_NODE_IMAGE:-}" ]]; then IMAGE_ARGS=(--image "${KIND_NODE_IMAGE}"); fi

need() { command -v "$1" >/dev/null || { echo "lab: '$1' is not installed (see README, Prerequisites)" >&2; exit 1; }; }

exists() { kind get clusters 2>/dev/null | grep -qx "${CLUSTER}"; }

up() {
  need "${CT}"; need kind; need kubectl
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
    echo "lab: check that ${CT} has enough memory (4 GB or more; for podman see" >&2
    echo "lab: 'podman machine inspect'), look at '${CT} ps' and '${CT} logs ${CLUSTER}-worker', then" >&2
    echo "lab: run 'make lab-reset' to start again." >&2
    exit 1
  fi
  status
}

down() { need kind; kind delete cluster --name "${CLUSTER}"; }

status() {
  need kubectl
  kubectl --context "${CTX}" get nodes -o wide
  echo
  echo "Ready or not, and why? The kubelet's own answer, per node:"
  kubectl --context "${CTX}" get nodes \
    -o custom-columns='NODE:.metadata.name,POD_CIDR:.spec.podCIDR,READY_REASON:.status.conditions[?(@.type=="Ready")].message'
}

# The lab's node containers, one name per line.
nodes() {
  local list
  list="$(kind get nodes --name "${CLUSTER}" 2>/dev/null)"
  if [[ -z "${list}" ]]; then
    echo "lab: cluster '${CLUSTER}' does not exist. Run 'make lab' first." >&2
    exit 1
  fi
  echo "${list}"
}

# Copy the plugin binary and its config onto every node. This is what the
# agent's DaemonSet will do from Milestone 4; until then the lab does it by hand.
# Each node gets its own pod address range: the POD_CIDR placeholder in the
# conflist becomes the PodCIDR that Kubernetes assigned to that node.
# OTLP_ENDPOINT becomes the address of the lab's Jaeger when 'make lab-observe'
# has started one, and FAIL_STEP the step named in OWLCNI_FAIL_STEP; both are
# empty otherwise, which means "no trace export" and "no fault".
install() {
  need "${CT}"; need kind; need go; need kubectl
  local first arch goarch bin node cidr otlp fail
  otlp="$(otlp_endpoint)"
  fail="${OWLCNI_FAIL_STEP:-}"
  if [[ -n "${otlp}" ]]; then echo "lab: traces go to ${otlp}"; else echo "lab: no Jaeger in the lab, traces are not exported (see 'make lab-observe')"; fi
  if [[ -n "${fail}" ]]; then echo "lab: FAULT SWITCH ON: step '${fail}' will fail on every node. Run 'make lab-install' without FAIL_STEP to switch it off."; fi
  first="$(nodes | head -1)"
  arch="$(${CT} exec "${first}" uname -m)"
  case "${arch}" in
    aarch64|arm64) goarch=arm64 ;;
    x86_64) goarch=amd64 ;;
    *) echo "lab: node architecture '${arch}' is not supported; use an arm64 or amd64 container host" >&2; exit 1 ;;
  esac
  bin="${ROOT}/bin/linux-${goarch}/owlcni"
  echo "lab: building owlcni for linux/${goarch}"
  (cd "${ROOT}" && CGO_ENABLED=0 GOOS=linux GOARCH="${goarch}" go build \
    -ldflags "-X github.com/kKEo/owlcni/internal/buildinfo.Version=${VERSION:-dev}" \
    -o "${bin}" ./cmd/owlcni)
  for node in $(nodes); do
    cidr="$(kubectl --context "${CTX}" get node "${node}" -o jsonpath='{.spec.podCIDR}')"
    if [[ -z "${cidr}" ]]; then
      echo "lab: node ${node} has no PodCIDR yet. Wait a few seconds and run 'make lab-install' again;" >&2
      echo "lab: 'make lab-status' shows the POD_CIDR column." >&2
      exit 1
    fi
    echo "lab: installing on ${node}: /opt/cni/bin/owlcni, /etc/cni/net.d/$(basename "${CONFLIST}") (subnet ${cidr})"
    ${CT} cp "${bin}" "${node}:/opt/cni/bin/owlcni"
    sed -e "s|POD_CIDR|${cidr}|" -e "s|OTLP_ENDPOINT|${otlp}|" -e "s|FAIL_STEP|${fail}|" "${CONFLIST}" \
      | ${CT} exec -i "${node}" sh -c "cat > /etc/cni/net.d/$(basename "${CONFLIST}")"
  done
  echo "lab: done. The runtime picks the config up within a few seconds; see 'make lab-status'."
}

# The OTLP/HTTP address of the lab's Jaeger, or nothing when it is not deployed.
# Jaeger runs with hostNetwork on the control-plane node, so it is that node's IP.
otlp_endpoint() {
  local ip
  kubectl --context "${CTX}" -n owlcni-system get deployment jaeger >/dev/null 2>&1 || return 0
  ip="$(kubectl --context "${CTX}" get nodes -l node-role.kubernetes.io/control-plane \
    -o jsonpath='{.items[0].status.addresses[?(@.type=="InternalIP")].address}')"
  [[ -n "${ip}" ]] && echo "http://${ip}:4318"
}

# Start Jaeger in the lab and point the plugin on every node at it.
observe() {
  need kubectl
  kubectl --context "${CTX}" apply -f "${ROOT}/deploy/jaeger.yaml"
  echo "lab: waiting for Jaeger (the first start downloads its image)"
  if ! kubectl --context "${CTX}" -n owlcni-system rollout status deployment/jaeger --timeout=180s; then
    echo "lab: Jaeger did not start. Look at 'kubectl --context ${CTX} -n owlcni-system describe pod -l app=jaeger':" >&2
    echo "lab: the usual causes are a node without internet access for the image, or a control-plane node that is NotReady (run 'make lab-install')." >&2
    exit 1
  fi
  install
  echo
  echo "lab: Jaeger is running. To open its UI, keep this command running in another terminal:"
  echo "  kubectl --context ${CTX} -n owlcni-system port-forward deploy/jaeger 16686"
  echo "lab: then open http://localhost:16686 and pick the service 'owlcni'."
}

uninstall() {
  need "${CT}"; need kind
  local node
  for node in $(nodes); do
    echo "lab: removing OwlCNI from ${node}"
    ${CT} exec "${node}" rm -f /opt/cni/bin/owlcni "/etc/cni/net.d/$(basename "${CONFLIST}")"
  done
}

# Print the call log of every node (or of the one named in $1).
calls() {
  need "${CT}"; need kind
  local node log=/var/log/owlcni/calls.jsonl
  for node in ${1:-$(nodes)}; do
    echo "== ${node}: ${log}"
    if ! ${CT} exec "${node}" test -f "${log}"; then
      echo "(no calls yet: run 'make lab-install' and start a pod on this node)"
    elif command -v jq >/dev/null; then
      ${CT} exec "${node}" cat "${log}" | jq .
    else
      ${CT} exec "${node}" cat "${log}"
    fi
  done
}

# Print the event log of every node (or of the one named in $1): one line per
# step, with the state before and after.
events() {
  need "${CT}"; need kind
  local node log=/var/log/owlcni/events.jsonl
  for node in ${1:-$(nodes)}; do
    echo "== ${node}: ${log}"
    if ! ${CT} exec "${node}" test -f "${log}"; then
      echo "(no events yet: start a pod on this node)"
    elif command -v jq >/dev/null; then
      ${CT} exec "${node}" cat "${log}" | jq -c '{time, trace: .trace_id[0:8], verb, pod, step, object, result, error, before, after}'
    else
      ${CT} exec "${node}" cat "${log}"
    fi
  done
}

# Show what OwlCNI built on every node (or on the one named in $1): the
# leases, the attachment records and the bridge with its ports.
state() {
  need "${CT}"; need kind
  local node
  for node in ${1:-$(nodes)}; do
    echo "== ${node}"
    echo "-- leases (/var/lib/owlcni/ipam)"
    ${CT} exec "${node}" sh -c 'ls /var/lib/owlcni/ipam/*.json 2>/dev/null | while read -r f; do printf "%s  " "$(basename "$f" .json)"; tr -d "\n " < "$f"; echo; done'
    echo "-- attachment records (/var/lib/owlcni/ifaces)"
    ${CT} exec "${node}" sh -c 'ls /var/lib/owlcni/ifaces/ 2>/dev/null'
    echo "-- bridge owl0 and its ports"
    ${CT} exec "${node}" sh -c 'ip -br addr show owl0 2>/dev/null; ip -br link show master owl0 2>/dev/null' || true
  done
}

# Run a command on a node, for example: lab.sh exec owlcni-worker ip route
node_exec() {
  need "${CT}"
  if [[ $# -lt 2 ]]; then echo "usage: $0 exec <node> <command...>" >&2; exit 2; fi
  local node="$1"; shift
  if [[ -t 0 ]]; then "${CT}" exec -it "${node}" "$@"; else "${CT}" exec -i "${node}" "$@"; fi
}

case "${1:-}" in
  exec) shift; node_exec "$@" ;;
  up) up ;;
  down) down ;;
  reset) down; up ;;
  status) status ;;
  install) install ;;
  uninstall) uninstall ;;
  observe) observe ;;
  calls) calls "${2:-}" ;;
  events) events "${2:-}" ;;
  state) state "${2:-}" ;;
  *) echo "usage: $0 up|down|reset|status|install|uninstall|observe|calls [node]|events [node]|state [node]|exec <node> <command...>" >&2; exit 2 ;;
esac
