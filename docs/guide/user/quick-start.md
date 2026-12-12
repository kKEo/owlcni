# Quick start

This walk-through takes you from nothing to a running practice cluster and your first pod,
explained step by step. It takes about ten minutes, most of it waiting for downloads the
first time.

## Before you start

You need these programs. Each link leads to its install page.

- [Go](https://go.dev/dl/), to build OwlCNI
- [podman](https://podman.io/docs/installation), to run the practice cluster's machines as
  containers (Docker works too, see the tip below)
- [kind](https://kind.sigs.k8s.io/docs/user/quick-start/#installation), which creates the
  practice cluster
- [kubectl](https://kubernetes.io/docs/tasks/tools/), the Kubernetes command line tool
- `git` and `make`

On a Mac, give the podman machine at least 4 GB of memory. `podman machine inspect` shows
what it has.

> **Tip.** To use Docker instead of podman, put `CONTAINER_TOOL=docker` in front of every
> `make` command on this page, for example `CONTAINER_TOOL=docker make lab`.

## Steps

1. **Get the code.**

   ```bash
   git clone https://github.com/kKEo/owlcni.git
   cd owlcni
   ```

2. **Create the practice cluster.** It has three nodes: one that runs Kubernetes itself and
   two that run your pods.

   ```bash
   make lab
   ```

   You should see three nodes, all with the status `NotReady`. That is correct: the cluster
   has no pod network yet, and the last column says so.

3. **Install OwlCNI.** This builds it and starts it on every node.

   ```bash
   make lab-install
   ```

   It ends with `lab: done. Every node is Ready`. The nodes turned ready because they now
   have a network plugin.

4. **Start a pod.** The long option only says on which node it should run.

   ```bash
   kubectl --context kind-owlcni run web-1 --image=busybox:1.36 \
     --overrides='{"spec":{"nodeName":"owlcni-worker"}}' -- sleep 3600
   kubectl --context kind-owlcni wait --for=condition=Ready pod/web-1 --timeout=120s
   ```

   You should see `pod/web-1 condition met`.

5. **Ask OwlCNI what it did for that pod.**

   ```bash
   make build
   bin/owlctl --context kind-owlcni explain pod/web-1
   ```

   You get the pod's whole network story on one screen: its address, the two ends of the
   virtual cable that connects it, the routes to the other nodes, and at the bottom the
   nine steps OwlCNI took, in order, with how long each took.

That list of steps is what OwlCNI is for. Every line in it is something that changed on the
node because your pod was created.

## Tidy up

Delete the pod, and when you are done for the day, the whole cluster:

```bash
kubectl --context kind-owlcni delete pod web-1
make lab-down
```

## Next

- [How it works](how-it-works.md) explains the parts you just used.
- [Everyday use](everyday-use.md) shows what else you can ask and watch.
- In a hurry? `make demo` creates a fresh cluster and tells the whole story in about five
  minutes, one chapter at a time.
