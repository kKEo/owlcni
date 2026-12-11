# Guide 1: Hello, CNI

**Goal:** read the exact conversation between the container runtime and a CNI
plugin for one pod.

In this milestone OwlCNI answers every verb but builds no network. `ADD`
returns a fixed result, and each call is written as one JSON line to
`/var/log/owlcni/calls.jsonl` on the node.

## Run it

```sh
make lab            # 3 nodes, all NotReady
make lab-install    # plugin + config onto every node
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
  conflist plus the `cniVersion` and `name` the runtime adds.
- **The `ADD` answer** on stdout: one interface and one address. The runtime
  takes the pod IP from it, which is why `kubectl get pods -o wide` shows
  `192.0.2.2` for every pod.
- **`DEL`** for `web-1`: the same container ID, and stdin now also holds
  `prevResult`, the answer `ADD` gave.

containerd does not send `VERSION` here. Ask by hand to see the answer:

```sh
docker exec -e CNI_COMMAND=VERSION owlcni-worker sh -c \
  'echo "{\"cniVersion\":\"1.1.0\"}" | /opt/cni/bin/owlcni'
```

## Why the pods are not really networked

`kubectl get pods -A -o wide` shows CoreDNS `Running` but never ready, and all
pods with the same IP. No interface was created in any pod: look inside one
with `docker exec owlcni-worker crictl pods` and
`docker exec owlcni-worker ip netns list`. Milestone 2 replaces the fixed
answer with a real veth pair, bridge and address.

## Break it and find out why

Written in Milestone 7.
