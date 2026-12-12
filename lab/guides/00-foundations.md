# Guide 0: Why the nodes are NotReady

**Goal:** see a cluster without a pod network, and learn who decides that a
node is "ready" and by what.

**You need:** the tools from the README's prerequisites. This guide starts a
fresh lab; a lab that exists is deleted first.

## Run it

```sh
make lab-reset     # delete the lab if there is one, create it again
make lab-status
```

All three nodes are `NotReady`, and the last column says why:

```
container runtime network not ready: NetworkReady=false reason:NetworkPluginNotReady
message:Network plugin returns error: cni plugin not initialized
```

That is expected. kind normally installs a pod network of its own, kindnet;
[`lab/kind-config.yaml`](../kind-config.yaml) switches it off with
`disableDefaultCNI: true`, so that OwlCNI can be the only one.

## What to look at

Four parties pass the news along:

1. **The CNI config directory** on the node is empty, and so is nothing in
   the plugin directory that would be OwlCNI:

   ```sh
   ./lab/lab.sh exec owlcni-worker ls -la /etc/cni/net.d
   ./lab/lab.sh exec owlcni-worker ls /opt/cni/bin
   ```

   (`/opt/cni/bin` holds a few standard plugins that kind ships. A plugin
   without a config is never called.)

2. **The container runtime** (containerd) looks into that directory. It
   finds no config and reports its network as not ready.

3. **The kubelet** asks the runtime and turns the answer into the node's
   `Ready` condition:

   ```sh
   kubectl --context kind-owlcni get node owlcni-worker \
     -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}{"\n"}'
   ```

4. **Kubernetes** puts a taint on every node that is not ready, and the
   scheduler keeps ordinary pods away from it:

   ```sh
   kubectl --context kind-owlcni describe node owlcni-worker | grep -A2 Taints
   kubectl --context kind-owlcni -n kube-system get pods -o wide
   ```

   CoreDNS is `Pending`. The pods that do run (API server, etcd, kube-proxy)
   use the network of their node (`hostNetwork: true`): they need no pod
   network, and they tolerate the taint.

One thing already works: each node has its own range of pod addresses,
because the cluster was created with `podSubnet: 10.244.0.0/16`. `make
lab-status` shows it in the `POD_CIDR` column. OwlCNI will hand out pod
addresses from it.

## Break it and find out why

"Ready" means less than it sounds like. Give one node a CNI config that
names a plugin which does not exist:

```sh
./lab/lab.sh exec owlcni-worker sh -c \
  'echo "{\"cniVersion\": \"1.1.0\", \"name\": \"nothing\", \"plugins\": [{\"type\": \"nothing\"}]}" > /etc/cni/net.d/99-nothing.conflist'
sleep 30
make lab-status
```

`owlcni-worker` is still `NotReady`, but the reason changed to
`failed to find plugin "nothing" in path [/opt/cni/bin]`. The runtime found
a config, tried to ask the plugin whether it is ready (the CNI verb `STATUS`)
and could not start it.

`STATUS` exists since CNI 1.1.0. Say that the config is of version 1.0.0:

```sh
./lab/lab.sh exec owlcni-worker sh -c \
  'echo "{\"cniVersion\": \"1.0.0\", \"name\": \"nothing\", \"plugins\": [{\"type\": \"nothing\"}]}" > /etc/cni/net.d/99-nothing.conflist'
sleep 30
make lab-status
```

Now `owlcni-worker` is `Ready`, with a plugin that does not exist. With the
old version the runtime has nothing to ask: a config file is all the proof
it gets. Start a pod there and look at what the kubelet reports:

```sh
kubectl --context kind-owlcni run lost --image=busybox:1.36 \
  --overrides='{"spec":{"nodeName":"owlcni-worker"}}' -- sleep 3600
sleep 15
kubectl --context kind-owlcni describe pod lost | tail -3
```

`FailedCreatePodSandBox ... failed to find plugin "nothing"`: the node said
"ready" and the first pod proved it wrong. This is why OwlCNI writes its
config in version 1.1.0 and answers `STATUS` honestly
([guide 4](04-multi-node.md) shows it doing that).

Clean up, so that the node is `NotReady` again:

```sh
kubectl --context kind-owlcni delete pod lost --wait=false
./lab/lab.sh exec owlcni-worker rm /etc/cni/net.d/99-nothing.conflist
```

Next: [guide 1](01-hello-cni.md) installs OwlCNI and reads what the runtime
says to it.
