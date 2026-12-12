# Glossary

The words this guide uses, in alphabetical order.

**Agent.** The OwlCNI program that runs on every node for as long as the node is up. It
connects pods and keeps the records.

**Bridge.** A virtual network switch inside a node. Everything plugged into it can reach
everything else plugged into it. OwlCNI's is named `owl0`.

**CNI.** Container Network Interface: the small, agreed set of requests Kubernetes uses to
ask a network plugin to connect or disconnect a pod.

**Container runtime.** The part of Kubernetes on each node that starts and stops
containers. It is what sends requests to the network plugin.

**Dry run.** Going through the steps for a pretend pod and reporting what each would
change, without changing anything.

**Event log.** A file on each node with one line per step: what was changed, for which
pod, and the state before and after.

**Jaeger.** A program with a web page that shows traces as timelines. The practice cluster
can run one.

**kubeconfig.** The file on your computer that tells `kubectl` and `owlctl` which clusters
you can reach and how.

**Lease.** OwlCNI's note that one address belongs to one pod. An address with a lease is
not given to anyone else.

**Network plugin.** The program that gives pods their addresses and connects them. Every
Kubernetes cluster has one; OwlCNI is one.

**Node.** A machine that is part of a Kubernetes cluster. In the practice cluster each
node is a container on your computer.

**owlctl.** The OwlCNI program you run on your own computer to ask what was done and why.

**Pod.** The smallest thing Kubernetes runs: one or more containers that share one network
address.

**Practice cluster.** The three-node Kubernetes cluster that `make lab` creates on your
computer. The repository calls it "the lab".

**Prometheus.** A program that collects measurements over time and shows them on a web
page. The practice cluster can run one.

**Route.** A rule on a node that says where to send packets for a range of addresses.

**Step.** One named action OwlCNI takes, such as creating a virtual cable. Every step is
recorded.

**Trace.** The steps of one request shown together, in order, with how long each took.

**Trace ID.** The number that identifies one trace. It appears in the event log, in Jaeger
and in Kubernetes' messages about the pod.

**Tunnel.** A way to send a packet between nodes by wrapping it inside another packet.
OwlCNI's optional tunnel uses a method named VXLAN.

**veth pair.** A virtual network cable with two ends. OwlCNI puts one end into the pod and
plugs the other into the bridge.
