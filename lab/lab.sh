#!/usr/bin/env bash
# Manage the OwlCNI kind lab: up | down | reset | status | install | image |
# uninstall | observe | logs | calls | events | state | exec.
set -euo pipefail

CLUSTER="${OWLCNI_CLUSTER:-owlcni}"
CONFIG="$(cd "$(dirname "$0")" && pwd)/kind-config.yaml"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
CONFLIST="10-owlcni.conflist"
IMAGE="${OWLCNI_IMAGE:-localhost/owlcni-agent:dev}"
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

# The architecture the lab's nodes run on, as Go names it.
node_goarch() {
  local arch
  arch="$("${CT}" exec "$(nodes | head -1)" uname -m)"
  case "${arch}" in
    aarch64|arm64) echo arm64 ;;
    x86_64) echo amd64 ;;
    *) echo "lab: node architecture '${arch}' is not supported; use an arm64 or amd64 container host" >&2; exit 1 ;;
  esac
}

# Build the agent's image for the lab's nodes: cross-build the two binaries
# with the Go on this machine, then put them into the image (see Dockerfile).
image() {
  need "${CT}"; need go
  local goarch c
  goarch="$(node_goarch)"
  for c in owlcni owlcni-agent; do
    echo "lab: building ${c} for linux/${goarch}"
    (cd "${ROOT}" && CGO_ENABLED=0 GOOS=linux GOARCH="${goarch}" go build \
      -ldflags "-s -w -X github.com/kKEo/owlcni/internal/buildinfo.Version=${VERSION:-dev}" \
      -o "bin/linux-${goarch}/${c}" "./cmd/${c}")
  done
  echo "lab: building image ${IMAGE}"
  if ! "${CT}" build --quiet --platform "linux/${goarch}" -t "${IMAGE}" -f "${ROOT}/Dockerfile" "${ROOT}" >/dev/null; then
    echo "lab: the image build failed. Run it by hand to see why:" >&2
    echo "lab:   ${CT} build --platform linux/${goarch} -t ${IMAGE} ${ROOT}" >&2
    echo "lab: the first build downloads alpine and nftables, so it needs internet access." >&2
    exit 1
  fi
}

# Copy the image onto every node. The nodes cannot pull it: it exists only on
# this machine. An archive is the way that works with podman and with Docker.
load() {
  need kind
  local dir
  dir="$(mktemp -d)"
  "${CT}" save -o "${dir}/owlcni-agent.tar" "${IMAGE}"
  echo "lab: loading the image onto the nodes"
  kind load image-archive "${dir}/owlcni-agent.tar" --name "${CLUSTER}" >/dev/null
  rm -rf "${dir}"
}

# The cluster's pod range, as the controller manager was started with it.
cluster_cidr() {
  local cidr
  cidr="$(kubectl --context "${CTX}" -n kube-system get pods -l component=kube-controller-manager \
    -o jsonpath='{.items[0].spec.containers[0].command}' 2>/dev/null | tr ',' '\n' | tr -d '"[]' | sed -n 's/^--cluster-cidr=//p')"
  echo "${cidr:-10.244.0.0/16}"
}

# Write the agent's settings and (re)start the agent on every node.
# The trace endpoint is the lab's Jaeger when 'make lab-observe' has started
# one; OWLCNI_FAIL_STEP names a step that fails on purpose; OWLCNI_ROUTING
# picks the routing module (static or vxlan).
configure() {
  need kubectl
  local otlp fail cidr routing
  otlp="$(otlp_endpoint)"
  fail="${OWLCNI_FAIL_STEP:-}"
  cidr="$(cluster_cidr)"
  # The routing module: what OWLCNI_ROUTING says, else what the lab runs
  # now, else static. So 'make lab-observe' does not switch it back.
  routing="${OWLCNI_ROUTING:-}"
  if [[ -z "${routing}" ]]; then
    routing="$(kubectl --context "${CTX}" -n owlcni-system get configmap owlcni-config -o jsonpath='{.data.routing}' 2>/dev/null || true)"
  fi
  routing="${routing:-static}"
  case "${routing}" in
    static|vxlan) ;;
    *) echo "lab: unknown routing module '${routing}': use ROUTING=static or ROUTING=vxlan" >&2; exit 2 ;;
  esac
  echo "lab: routing module: ${routing}"
  if [[ -n "${otlp}" ]]; then echo "lab: traces go to ${otlp}"; else echo "lab: no Jaeger in the lab, traces are not exported (see 'make lab-observe')"; fi
  if [[ -n "${fail}" ]]; then echo "lab: FAULT SWITCH ON: step '${fail}' will fail on every node. Run 'make lab-install' without FAIL_STEP to switch it off."; fi

  kubectl --context "${CTX}" create namespace owlcni-system --dry-run=client -o yaml | kubectl --context "${CTX}" apply -f - >/dev/null
  kubectl --context "${CTX}" -n owlcni-system create configmap owlcni-config \
    --from-literal=clusterCIDR="${cidr}" --from-literal=otlpEndpoint="${otlp}" --from-literal=failStep="${fail}" --from-literal=routing="${routing}" \
    --dry-run=client -o yaml | kubectl --context "${CTX}" apply -f - >/dev/null
  kubectl --context "${CTX}" apply -f "${ROOT}/deploy/owlcni.yaml" >/dev/null
  # The image tag and the ConfigMap's name stay the same, so Kubernetes sees
  # no change by itself: restart the agents to pick both up.
  kubectl --context "${CTX}" -n owlcni-system rollout restart daemonset/owlcni-agent >/dev/null
  echo "lab: waiting for the agent on every node"
  if ! kubectl --context "${CTX}" -n owlcni-system rollout status daemonset/owlcni-agent --timeout=120s >/dev/null; then
    echo "lab: the agent did not start on every node. Its log says why:" >&2
    echo "lab:   kubectl --context ${CTX} -n owlcni-system get pods -o wide" >&2
    echo "lab:   kubectl --context ${CTX} -n owlcni-system logs -l app=owlcni-agent --prefix --tail=20" >&2
    exit 1
  fi
  if ! kubectl --context "${CTX}" wait --for=condition=Ready nodes --all --timeout=90s >/dev/null; then
    echo "lab: the agents run but a node is still NotReady. 'make lab-status' shows the kubelet's reason." >&2
    exit 1
  fi
  echo "lab: done. Every node is Ready; see 'make lab-status'."
}

# Install OwlCNI: build the agent's image, load it onto the nodes and start
# the agent everywhere. The agent does the rest on its node: it copies the
# plugin into /opt/cni/bin and writes /etc/cni/net.d/10-owlcni.conflist.
install() {
  need "${CT}"; need kind; need go; need kubectl
  image
  load
  configure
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

# Start Jaeger and Prometheus in the lab and point the agents at Jaeger.
observe() {
  need kubectl
  local d
  # Both need nodes that are Ready, so OwlCNI comes first.
  if ! kubectl --context "${CTX}" -n owlcni-system get daemonset owlcni-agent >/dev/null 2>&1; then
    install
  fi
  kubectl --context "${CTX}" apply -f "${ROOT}/deploy/jaeger.yaml" -f "${ROOT}/deploy/prometheus.yaml" >/dev/null
  echo "lab: waiting for Jaeger and Prometheus (the first start downloads their images)"
  for d in jaeger prometheus; do
    if ! kubectl --context "${CTX}" -n owlcni-system rollout status "deployment/${d}" --timeout=240s >/dev/null; then
      echo "lab: ${d} did not start. Look at 'kubectl --context ${CTX} -n owlcni-system describe pod -l app=${d}':" >&2
      echo "lab: the usual causes are a node without internet access for the image, or a node that is NotReady ('make lab-status')." >&2
      exit 1
    fi
  done
  configure
  echo
  echo "lab: Jaeger and Prometheus are running. To open them, keep these running in other terminals:"
  echo "  kubectl --context ${CTX} -n owlcni-system port-forward deploy/jaeger 16686      # http://localhost:16686, service 'owlcni'"
  echo "  kubectl --context ${CTX} -n owlcni-system port-forward deploy/prometheus 9090   # http://localhost:9090, try owlcni_cni_calls_total"
}

uninstall() {
  need "${CT}"; need kind; need kubectl
  local node
  kubectl --context "${CTX}" -n owlcni-system delete daemonset/owlcni-agent configmap/owlcni-config serviceaccount/owlcni-agent --ignore-not-found
  kubectl --context "${CTX}" delete clusterrolebinding/owlcni-agent clusterrole/owlcni-agent --ignore-not-found
  for node in $(nodes); do
    echo "lab: removing OwlCNI's plugin and config from ${node}"
    "${CT}" exec "${node}" rm -f /opt/cni/bin/owlcni "/etc/cni/net.d/${CONFLIST}" /run/owlcni/agent.sock
  done
}

# Print what the agent on every node (or on the one named in $1) logged.
logs() {
  need kubectl
  if [[ -n "${1:-}" ]]; then
    kubectl --context "${CTX}" -n owlcni-system logs -l app=owlcni-agent --prefix --tail=200 --field-selector "spec.nodeName=${1}" 2>/dev/null \
      || kubectl --context "${CTX}" -n owlcni-system logs "$(kubectl --context "${CTX}" -n owlcni-system get pods -l app=owlcni-agent --field-selector "spec.nodeName=${1}" -o name | head -1)" --tail=200
  else
    kubectl --context "${CTX}" -n owlcni-system logs -l app=owlcni-agent --prefix --tail=50
  fi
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
    echo "-- routes to other nodes (ip route show proto 158)"
    ${CT} exec "${node}" ip route show proto 158 || true
    if ${CT} exec "${node}" ip link show owlvx0 >/dev/null 2>&1; then
      echo "-- tunnel owlvx0: the interface, who has each tunnel end (ip neigh), and on which node (bridge fdb)"
      ${CT} exec "${node}" sh -c 'ip -d -br link show owlvx0; ip -br addr show owlvx0; ip neigh show dev owlvx0; bridge fdb show dev owlvx0 | grep dst' || true
    fi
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
  configure) configure ;;
  image) image ;;
  logs) logs "${2:-}" ;;
  uninstall) uninstall ;;
  observe) observe ;;
  calls) calls "${2:-}" ;;
  events) events "${2:-}" ;;
  state) state "${2:-}" ;;
  *) echo "usage: $0 up|down|reset|status|install|configure|image|uninstall|observe|logs [node]|calls [node]|events [node]|state [node]|exec <node> <command...>" >&2; exit 2 ;;
esac
