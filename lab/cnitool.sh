#!/usr/bin/env bash
# Drive OwlCNI with cnitool, the small reference runtime of the CNI project,
# against a throwaway network namespace. No Kubernetes is involved: this is
# the shortest way to see ADD, CHECK and DEL do their work.
#
# It needs root on Linux. From any machine with podman or Docker: `make test-cnitool`.
set -euo pipefail

if [[ "$(uname -s)" != "Linux" || "$(id -u)" != "0" ]]; then
  echo "cnitool.sh: this script needs root on Linux. Run 'make test-cnitool', which starts it in a container." >&2
  exit 1
fi

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
WORK="$(mktemp -d)"
NS="owlcni-cnitool"
BRIDGE="owlct0"
CNI_LIB_VERSION="$(cd "${ROOT}" && go list -m -f '{{.Version}}' github.com/containernetworking/cni)"

if ! command -v ip >/dev/null || ! command -v ping >/dev/null; then
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -qq >/dev/null && apt-get install -y -qq iproute2 iputils-ping >/dev/null 2>&1
fi

cleanup() {
  ip netns del "${NS}" 2>/dev/null || true
  ip link del "${BRIDGE}" 2>/dev/null || true
  rm -rf "${WORK}"
}
trap cleanup EXIT

echo "== build owlcni and cnitool ${CNI_LIB_VERSION}"
mkdir -p "${WORK}/bin" "${WORK}/net.d"
(cd "${ROOT}" && CGO_ENABLED=0 go build -buildvcs=false -o "${WORK}/bin/owlcni" ./cmd/owlcni)
GOBIN="${WORK}/bin" go install "github.com/containernetworking/cni/cnitool@${CNI_LIB_VERSION}"

cat > "${WORK}/net.d/10-owlcni.conflist" <<CONF
{
  "cniVersion": "1.1.0",
  "name": "owlcni",
  "plugins": [
    {"type": "owlcni", "subnet": "10.97.0.0/24", "bridge": "${BRIDGE}",
     "dataDir": "${WORK}/data", "logFile": "${WORK}/calls.jsonl"}
  ]
}
CONF

export CNI_PATH="${WORK}/bin" NETCONFPATH="${WORK}/net.d"
cnitool="${WORK}/bin/cnitool"
ip netns add "${NS}"
NSPATH="/var/run/netns/${NS}"

fail() { echo "FAILED: $*" >&2; exit 1; }

echo "== ADD as a dry run (OWLCNI_EXPLAIN=1): every step is reported, nothing is built"
OWLCNI_EXPLAIN=1 OWLCNI_EVENT_LOG="${WORK}/dry-run.jsonl" "${cnitool}" add owlcni "${NSPATH}" >/dev/null
sed -e 's/.*"step":"\([^"]*\)".*"result":"\([^"]*\)".*/  \1: \2/' "${WORK}/dry-run.jsonl"
grep -q '"result":"dry-run"' "${WORK}/dry-run.jsonl" || fail "the dry run recorded no steps"
ip link show "${BRIDGE}" >/dev/null 2>&1 && fail "the dry run created bridge ${BRIDGE}"
ip -n "${NS}" link show eth0 >/dev/null 2>&1 && fail "the dry run created eth0 in the namespace"
[[ -z "$(ls "${WORK}/data/ipam" 2>/dev/null | grep -v '^\.lock$' || true)" ]] || fail "the dry run took a lease"

echo "== ADD"
"${cnitool}" add owlcni "${NSPATH}"
echo
echo "== what ADD built"
ip -br addr show "${BRIDGE}"
ip -br link show master "${BRIDGE}"
ip -n "${NS}" -br addr show eth0
ip -n "${NS}" route
ls "${WORK}/data/ipam" "${WORK}/data/ifaces"

echo "== the pod reaches its gateway"
ip netns exec "${NS}" ping -c 1 -W 2 10.97.0.1 >/dev/null || fail "no answer from the gateway 10.97.0.1"

echo "== CHECK"
"${cnitool}" check owlcni "${NSPATH}" || fail "CHECK reported a healthy pod as broken"

echo "== DEL, twice"
"${cnitool}" del owlcni "${NSPATH}"
"${cnitool}" del owlcni "${NSPATH}" || fail "the second DEL failed; DEL must be repeatable"

echo "== nothing is left"
ip -n "${NS}" link show eth0 >/dev/null 2>&1 && fail "eth0 is still in the namespace"
[[ -z "$(ip -br link show master "${BRIDGE}")" ]] || fail "a veth is still plugged into ${BRIDGE}"
[[ -z "$(ls "${WORK}/data/ipam" | grep -v '^\.lock$' || true)" ]] || fail "a lease file is left"
[[ -z "$(ls "${WORK}/data/ifaces")" ]] || fail "an attachment record is left"

echo "== the conversation ($(wc -l < "${WORK}/calls.jsonl" | tr -d ' ') calls)"
grep -o '"verb":"[A-Z]*"' "${WORK}/calls.jsonl" | tr '\n' ' '
echo
echo "PASS"
