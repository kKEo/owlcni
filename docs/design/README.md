# Design notes

One short note per module. Each note says what the module is for, the interface
it will expose, what it records for transparency, and which milestone builds it.
Notes are written before the code and updated when the code proves them wrong.

| Note | Module | Built in |
| --- | --- | --- |
| [architecture.md](architecture.md) | Plugin binary, agent and owlctl | 1, 4, 5 |
| [cni.md](cni.md) | `pkg/cni`: spec, verbs, versions | 1 |
| [ipam.md](ipam.md) | `pkg/ipam`: pod IP allocation | 2 |
| [iface.md](iface.md) | `pkg/iface`: bridge, veth, netns | 2 |
| [observe.md](observe.md) | `pkg/observe`: traces, events, metrics | 3 |
| [route.md](route.md) | `pkg/route`: routes between nodes | 4 |
| [policy.md](policy.md) | `pkg/policy`: NetworkPolicy (optional) | 6 |
