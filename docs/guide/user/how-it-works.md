# How it works

This page explains the parts of OwlCNI and what happens when a pod is created. Read it once;
the other pages use its words.

## The picture

![On one Kubernetes node the container runtime calls the owlcni plugin, which hands the call to the owlcni-agent over a Unix socket. The agent leases an address, plugs the pod into the bridge owl0, keeps routes or a tunnel to the other nodes, writes an event log, and sends spans to Jaeger and metrics to Prometheus. The owlctl program on your machine asks the agent for its state through the Kubernetes API server.](images/architecture.svg)

## The problem OwlCNI solves

A pod starts its life with no connection to anything. Kubernetes does not connect it
itself. Instead it asks a **network plugin** to do it, using a small agreed set of requests
called **CNI** (Container Network Interface). The most important request is `ADD`: "here is
a new pod, connect it and tell me its address."

OwlCNI is such a plugin. What makes it different is that it treats each small action as a
**step** with a name, and records every step.

## Three programs

**The plugin** (`owlcni`) is tiny and lives for a fraction of a second. The part of
Kubernetes that starts containers, the **container runtime**, runs it once for each
request. The plugin passes the request on and prints the answer.

**The agent** (`owlcni-agent`) runs on every node for as long as the node is up. It does
the real work, and it remembers: which addresses are taken, what it built for each pod.

**owlctl** runs on your own machine. It asks the agents what they did and prints it in
words. It reaches them through Kubernetes, so it needs nothing but your usual access to
the cluster.

## What happens when a pod is created

1. The container runtime runs the plugin with the request `ADD`.
2. The plugin hands the request to the agent on the same node.
3. The agent picks a free address from the node's own range and writes down that it is
   taken. This note is called a **lease**.
4. The agent creates a **veth pair**: a virtual network cable with two ends. One end goes
   into the pod and becomes its `eth0`. The other stays on the node.
5. The agent plugs the node's end into a **bridge** named `owl0`. A bridge is a virtual
   switch: every pod on the node is plugged into it, so they can reach each other.
6. Inside the pod, the agent sets the address and tells the pod to send everything else
   to the bridge.
7. The agent answers with the pod's address, and Kubernetes shows it in
   `kubectl get pods -o wide`.

Each of these is one or more recorded steps. [Quick start](quick-start.md) showed you the
list.

## Reaching pods on other nodes

A bridge only connects the pods of one node. So that a pod can reach a pod on another
node, each agent keeps one **route** per other node: a rule that says "pods with these
addresses live over there". The agents watch the cluster and update the routes when a node
joins or leaves.

OwlCNI can cross between nodes in two ways, and you can switch between them to compare:

- **Plain routes:** the packet travels as it is. Simple, but all nodes must be on the same
  local network.
- **A VXLAN tunnel:** the packet is wrapped inside another packet addressed to the other
  node. It works across more kinds of networks, and costs a little space in every packet.

## Three ways to watch

Everything the agent does is recorded three times, each for a different question:

| Record | Answers | Where you see it |
|---|---|---|
| Event log | What exactly changed, with the state before and after | `owlctl events` |
| Trace | Which steps ran, in what order, and how long each took | Jaeger, a web page |
| Metrics | How many requests, how many addresses in use, over time | Prometheus, a web page |

One number, the **trace ID**, appears in all of them and in Kubernetes' own messages about
the pod, so you can go from any one to the others.

## Next

[Everyday use](everyday-use.md) shows how to look at each of these.
