# Trust and privacy

What OwlCNI touches, what it sends, and what you should not use it for.

## It is a teaching tool

OwlCNI is built to be understood, not to protect or to carry real traffic. Use it in the
practice cluster. Do not install it in a cluster that other people or real applications
depend on. In particular:

- **The agent has full control of the node it runs on.** It has to: creating network
  connections needs the highest rights. In the practice cluster a node is only a container
  on your computer.
- **Each agent answers questions without asking who is asking.** It serves its node's
  state and its measurements on port 9477 to anything that can reach the node, including
  every pod. The answers show pod names, addresses and container identifiers. They cannot
  change anything.
- **Traffic between nodes is not encrypted**, with plain routes or with the tunnel.
- **It does not restrict which pod may talk to which.** Kubernetes network policies have
  no effect.

## What it changes on your computer

The practice cluster lives inside containers that `kind` creates with podman (or Docker).

| Where | What |
|---|---|
| Containers | Three, named `owlcni-control-plane`, `owlcni-worker` and `owlcni-worker2` |
| Container images | The cluster's image, OwlCNI's own image (built on your machine, never uploaded), and Jaeger and Prometheus if you start them |
| Your Kubernetes settings | One entry named `kind-owlcni` in your kubeconfig file, added by `kind` |
| The repository folder | Built programs in `bin/` |

`make lab-down` deletes the containers and the kubeconfig entry. Images stay until you
remove them with your container tool.

Inside the practice nodes, OwlCNI writes its program and settings where Kubernetes looks
for network plugins, its notes about addresses and connections under `/var/lib/owlcni`,
and its logs under `/var/log/owlcni`. They disappear with the cluster.

## What leaves your computer

OwlCNI itself sends nothing to anyone. It has no usage reporting and makes no calls to
outside services.

- **Downloads.** Creating the cluster and starting pods downloads container images from
  public registries, as any Kubernetes cluster does. Building OwlCNI downloads the Go
  libraries it uses.
- **Traces.** Traces go only to the Jaeger that `make lab-observe` starts inside your
  practice cluster. Without it, no traces are sent anywhere.
- **owlctl** talks only to the cluster your kubeconfig names.

## What the records contain

The event log, the traces and the call log hold pod names, namespaces, addresses, container
identifiers and interface names. In the practice cluster that is harmless. Keep it in mind
before you paste a log somewhere public from any other cluster.
