# Guide 1: Hello, CNI

**Goal:** read the exact conversation between the container runtime and a CNI
plugin for one pod.

Each call is written as one JSON line to `/var/log/owlcni/calls.jsonl` on the
node. This guide was written for Milestone 1, where `ADD` returned a fixed
result and built no network. The conversation is the same today; only the
`ADD` answer is now real (see [guide 2](02-single-node.md)).

## Run it

```sh
make lab            # 3 nodes, all NotReady
make lab-install    # the agent on every node; it installs plugin + config
make lab-status     # the nodes are Ready now
```

Start one pod on a known node, delete it, and read that node's log:

```sh
kubectl --context kind-owlcni run web-1 --image=registry.k8s.io/pause:3.10 \
  --overrides='{"spec":{"nodeName":"owlcni-worker"}}'
kubectl --context kind-owlcni delete pod web-1
make lab-calls NODE=owlcni-worker
```

## What to look at

Each line has the verb, the `CNI_*` environment variables, what arrived on
stdin, what the plugin printed on stdout, the exit code and the duration.

- **`STATUS`** comes first and keeps coming: the runtime polls it to learn
  whether the plugin is ready. It has no container ID. An exit code of 0 with no
  output means "ready", and that is what turned the nodes `Ready`.
- **`ADD`** for `web-1`: `CNI_CONTAINERID` is the pod sandbox, `CNI_NETNS` the
  path of its network namespace, `CNI_IFNAME` is `eth0`, and `CNI_ARGS` carries
  `K8S_POD_NAMESPACE` and `K8S_POD_NAME`. stdin is the plugin's entry from the
  conflist plus the `cniVersion` and `name` the runtime adds. `agentSocket` in
  it is where the plugin sends the call (see [guide 4](04-multi-node.md)).
- **The `ADD` answer** on stdout: the interfaces and one address. The runtime
  takes the pod IP from it; it is what `kubectl get pods -o wide` shows.
- **`DEL`** for `web-1`: the same container ID, and stdin now also holds
  `prevResult`, the answer `ADD` gave.

containerd does not send `VERSION` here. Ask by hand to see the answer:

```sh
./lab/lab.sh exec owlcni-worker sh -c \
  'export CNI_COMMAND=VERSION; echo "{\"cniVersion\":\"1.1.0\"}" | /opt/cni/bin/owlcni'
```

## What Milestone 1 looked like

With the fixed answer every pod showed the IP `192.0.2.2`, no interface
existed in any pod, and CoreDNS never became ready. To see that state again,
check out the commit "Document Milestone 1 and add the Hello CNI guide".

## Break it and find out why

Written in Milestone 7.
