#!/usr/bin/env bash
# The whole OwlCNI story on a fresh lab, in about five minutes: a cluster
# without a pod network, OwlCNI installed, pods talking across nodes, one
# pod explained, a dry run, a failure made on purpose, and the same traffic
# through a VXLAN tunnel.
#
#   make demo                 stops after each chapter until you press Enter
#   DEMO_PAUSE=0 make demo    runs through without stopping
#
# It deletes the lab if there is one and creates it again. Every command it
# runs is printed first, so you can repeat any of them by hand; the guides in
# lab/guides explain each chapter in depth.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "${ROOT}"
K="kubectl --context kind-owlcni"
OWLCTL="bin/owlctl --context kind-owlcni"

# Stop between chapters only when somebody is there to press Enter.
PAUSE="${DEMO_PAUSE:-}"
if [[ -z "${PAUSE}" ]]; then
  if [[ -t 0 && -t 1 ]]; then PAUSE=1; else PAUSE=0; fi
fi

bold() { if [[ -t 1 ]]; then printf '\033[1m%s\033[0m\n' "$*"; else printf '%s\n' "$*"; fi; }

chapter() {
  if [[ "${PAUSE}" != "0" && -n "${STARTED:-}" ]]; then
    printf '\n[Enter for the next chapter, Ctrl-C to stop] '
    read -r _
  fi
  STARTED=1
  echo
  bold "== $*"
}

say() { printf '\n%s\n' "$*"; }

# Print a command, then run it.
run() {
  bold "\$ $*"
  "$@"
}

pod() { # pod <name> <node>
  run ${K} run "$1" --image=busybox:1.36 \
    --overrides="{\"spec\":{\"nodeName\":\"$2\",\"terminationGracePeriodSeconds\":1}}" -- sleep 3600
}

on_exit() {
  code=$?
  if [[ ${code} -ne 0 ]]; then
    echo
    echo "demo: a step failed (exit code ${code}); the command printed last is the one."
    echo "demo: 'make lab-status' and 'make lab-logs' show the lab's state. Start again with 'make demo',"
    echo "demo: or follow the chapter by hand in lab/guides."
  fi
}
trap on_exit EXIT

chapter "1. A cluster without a pod network (guide 0)"
say "Three nodes, and nothing that connects pods. kind's own network plugin is switched off."
run make lab-reset
say "Every node is NotReady. The last column is the kubelet's reason: the container runtime found no CNI config."

chapter "2. Install OwlCNI (guides 1 and 4)"
say "One agent per node. Each copies the plugin onto its node, sets up forwarding and routes, and writes the CNI config last."
run make build
run make lab-observe
run make lab-status
say "Ready. What the agent on one node did when it started:"
run ${OWLCTL} events --node owlcni-worker --verb "NODE SETUP"
run ${OWLCTL} events --node owlcni-worker --verb ROUTES

chapter "3. Pods on two nodes (guides 2 and 4)"
pod owl-a owlcni-worker
pod owl-b owlcni-worker2
run ${K} wait --for=condition=Ready pod/owl-a pod/owl-b --timeout=180s
run ${K} get pods -o wide
B="$(${K} get pod owl-b -o jsonpath='{.status.podIP}')"
say "From a pod on one node to a pod on the other, and to a Service (cluster DNS):"
run ${K} exec owl-a -- ping -c 2 "${B}"
run ${K} exec owl-a -- nslookup kubernetes.default.svc.cluster.local

chapter "4. One pod, explained (guide 5)"
say "Address, interfaces, routes, what OwlCNI recorded against what the kernel has, and the steps that built it:"
run ${OWLCTL} explain pod/owl-a
say "Each step with the state before and after:"
run ${OWLCTL} events --pod default/owl-a --full

chapter "5. A dry run (guide 5)"
say "What ADD would do for the next pod on that node. The real code runs; no change is carried out."
run ${OWLCTL} explain --dry-run node/owlcni-worker

chapter "6. A failure, made on purpose (guide 3)"
say "The lab's fault switch makes one step fail: here, adding the pod's default route."
run make lab-install FAIL_STEP=iface.pod.route
pod owl-broken owlcni-worker
run sleep 20
run ${K} get pod owl-broken
say "Kubernetes shows OwlCNI's own message, with the ID of the failed trace:"
bold "\$ ${K} describe pod owl-broken | tail -3"
${K} describe pod owl-broken | tail -3
say "Each attempt cleaned up after itself (the steps after the failed one), and no address is leased to the pod:"
run ${OWLCTL} events --pod default/owl-broken --limit 6
run ${OWLCTL} leases --node owlcni-worker
say "Switch the fault off. The runtime's next retry succeeds; nobody touches the pod."
run make lab-install
run ${K} wait --for=condition=Ready pod/owl-broken --timeout=180s
run ${K} delete pod owl-broken

chapter "7. The same traffic through a tunnel (guide 6)"
say "Until now each node had one plain route per other node:"
run ${OWLCTL} routes
say "Switch to VXLAN: packets between nodes are wrapped in UDP."
run make lab-install ROUTING=vxlan
run ${K} delete pod owl-a owl-b
pod owl-a owlcni-worker
pod owl-b owlcni-worker2
run ${K} wait --for=condition=Ready pod/owl-a pod/owl-b --timeout=180s
B="$(${K} get pod owl-b -o jsonpath='{.status.podIP}')"
run ${K} exec owl-a -- ping -c 2 "${B}"
run ${OWLCTL} routes
say "Per other node there are three entries now: a route, an ARP entry and an FDB entry."
run make lab-state NODE=owlcni-worker

chapter "8. Where to go from here"
run ${K} delete pod owl-a owl-b
run make lab-install ROUTING=static
cat <<'END'

The lab is running, on static routes, with Jaeger and Prometheus.

  Traces:   kubectl --context kind-owlcni -n owlcni-system port-forward deploy/jaeger 16686
            then http://localhost:16686, service "owlcni"
  Metrics:  kubectl --context kind-owlcni -n owlcni-system port-forward deploy/prometheus 9090
            then http://localhost:9090, try owlcni_cni_calls_total
  Guides:   lab/guides, one per chapter, each with things to break
  Tests:    make test-e2e
  The end:  make lab-down
END
