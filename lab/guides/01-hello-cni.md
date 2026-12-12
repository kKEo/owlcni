# Guide 1: Hello, CNI

**Goal:** read the exact conversation between the container runtime and a
CNI plugin for one pod, and have that conversation yourself.

**You need:** the lab from [guide 0](00-foundations.md), or any lab.

CNI is a small protocol. The runtime starts the plugin as a program, says
what it wants in environment variables (`CNI_COMMAND` and friends), writes
the network config to the plugin's stdin and reads the answer from its
stdout. OwlCNI records every such call as one JSON line in
`/var/log/owlcni/calls.jsonl` on the node.

## Run it

```sh
make lab            # does nothing when the lab is up
make lab-install    # the agent on every node; it installs plugin and config
make lab-status     # the nodes are Ready now
```

Start one pod on a known node, delete it, and read that node's log:

```sh
kubectl --context kind-owlcni run web-1 --image=registry.k8s.io/pause:3.10 \
  --overrides='{"spec":{"nodeName":"owlcni-worker"}}'
kubectl --context kind-owlcni wait --for=condition=Ready pod/web-1 --timeout=120s
kubectl --context kind-owlcni delete pod web-1
make lab-calls NODE=owlcni-worker
```

## What to look at

Each line has the verb, the `CNI_*` environment variables, what arrived on
stdin, what the plugin printed on stdout, the exit code and the duration.

- **`STATUS`** comes first and keeps coming: the runtime polls it to learn
  whether the plugin is ready. It has no container ID. An exit code of 0 with
  no output means "ready", and that is what turned the nodes `Ready`.
- **`ADD`** for `web-1`: `CNI_CONTAINERID` is the pod sandbox, `CNI_NETNS` the
  path of its network namespace, `CNI_IFNAME` is `eth0`, and `CNI_ARGS`
  carries `K8S_POD_NAMESPACE` and `K8S_POD_NAME`. stdin is the plugin's entry
  from the conflist plus the `cniVersion` and `name` the runtime adds.
  `agentSocket` in it is where the plugin sends the call
  (see [guide 4](04-multi-node.md)).
- **The `ADD` answer** on stdout: the interfaces and one address. The runtime
  takes the pod IP from it; it is what `kubectl get pods -o wide` shows.
- **`DEL`** for `web-1`: the same container ID, and stdin now also holds
  `prevResult`, the answer `ADD` gave.

The config the runtime reads is one small file, written by the agent:

```sh
./lab/lab.sh exec owlcni-worker cat /etc/cni/net.d/10-owlcni.conflist
```

## Break it and find out why

Be the runtime. The plugin is an ordinary program; call it on the node.

Ask which versions of the protocol it speaks (containerd never asks this):

```sh
./lab/lab.sh exec owlcni-worker sh -c \
  'echo "{\"cniVersion\":\"1.1.0\"}" | CNI_COMMAND=VERSION /opt/cni/bin/owlcni'
```

Call it with no verb at all. It says what it is and how it wants to be
called:

```sh
./lab/lab.sh exec owlcni-worker sh -c '/opt/cni/bin/owlcni < /dev/null'
```

Send `ADD` with a config that is not JSON:

```sh
./lab/lab.sh exec owlcni-worker sh -c \
  'echo "{ this is not JSON" | CNI_COMMAND=ADD CNI_CONTAINERID=by-hand CNI_NETNS=/nowhere CNI_IFNAME=eth0 CNI_PATH=/opt/cni/bin /opt/cni/bin/owlcni; echo "exit code $?"'
```

The answer is an error, and it is JSON on **stdout**, with exit code 1: that
is how the protocol reports failures (the spec, section 5). `code` 6 means
"could not decode"; the `msg` says what to fix.

Leave out something the protocol requires, the container ID:

```sh
./lab/lab.sh exec owlcni-worker sh -c \
  'echo "{\"cniVersion\":\"1.1.0\",\"name\":\"owlcni\",\"type\":\"owlcni\"}" | CNI_COMMAND=ADD CNI_NETNS=/nowhere CNI_IFNAME=eth0 CNI_PATH=/opt/cni/bin /opt/cni/bin/owlcni; echo "exit code $?"'
```

`code` 4: a required environment variable is missing. Ask for a version the
plugin does not speak:

```sh
./lab/lab.sh exec owlcni-worker sh -c \
  'echo "{\"cniVersion\":\"9.9.9\",\"name\":\"owlcni\",\"type\":\"owlcni\"}" | CNI_COMMAND=ADD CNI_CONTAINERID=by-hand CNI_NETNS=/nowhere CNI_IFNAME=eth0 CNI_PATH=/opt/cni/bin /opt/cni/bin/owlcni; echo "exit code $?"'
```

`code` 1: incompatible version. Every call you made is in the log too, next
to the runtime's:

```sh
make lab-calls NODE=owlcni-worker | tail -40
```

Next: [guide 2](02-single-node.md) looks at what `ADD` builds.
