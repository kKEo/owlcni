# Lab guides

Seven guides, one per milestone, in the order OwlCNI was built. Each has the
same parts: a goal, the commands to run, what to look at, and things to
break on purpose, with the explanation of what you then see.

| Guide | You learn | You break |
| --- | --- | --- |
| [00-foundations.md](00-foundations.md) | why a node without a CNI plugin is `NotReady`, and who says so | a config that names a plugin which does not exist |
| [01-hello-cni.md](01-hello-cni.md) | the conversation between runtime and plugin | the protocol, by calling the plugin by hand |
| [02-single-node.md](02-single-node.md) | what `ADD` builds: lease, veth pair, bridge | a lease file, to get two pods with one address |
| [03-observability.md](03-observability.md) | traces, events and metrics of every step | one step of `ADD`, and then the trace collector |
| [04-multi-node.md](04-multi-node.md) | the agent, routes between nodes, the packet path | the agent, and packet forwarding |
| [05-owlctl.md](05-owlctl.md) | `owlctl explain` and the dry run | a pod's cable, and a route |
| [06-dataplanes.md](06-dataplanes.md) | static routes against a VXLAN tunnel | one of the tunnel's three entries |

Start with guide 0 on a fresh lab. Every later guide also works on its own:
it installs what it needs and cleans up after itself.

Two shortcuts:

- `make demo` runs the whole story in about five minutes, chapter by
  chapter ([`lab/demo.sh`](../demo.sh)).
- `make test-guides` runs the commands of every guide on a fresh lab, to
  prove that the guides work as written
  ([`lab/check-guides.sh`](../check-guides.sh)). `make test-guides
  GUIDES="04 05"` runs some of them on the lab as it is.

## Conventions

- Commands are meant to be run from the top of the repository.
- A code block marked `sh` is run by `make test-guides`; one marked
  `sh no-check` is for you only (a port-forward that never returns).
- Where a command is *expected* to fail, the guide says so, and the line
  ends in `|| echo ...` so that a script does not stop there.
- The addresses in the text are examples. Yours come from `make lab-status`.
