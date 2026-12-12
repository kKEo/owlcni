# deploy/

Kubernetes manifests for the lab.

| File | What | Since |
| --- | --- | --- |
| [owlcni.yaml](owlcni.yaml) | OwlCNI itself: the agent DaemonSet, its ServiceAccount and RBAC (`make lab-install`) | Milestone 4 |
| [jaeger.yaml](jaeger.yaml) | Jaeger, receives and shows OwlCNI's traces (`make lab-observe`) | Milestone 3 |
| [prometheus.yaml](prometheus.yaml) | Prometheus, scrapes `/metrics` of every agent (`make lab-observe`) | Milestone 4 |

The agent's image is built from the [Dockerfile](../Dockerfile) at the top of
the repository by `make image`. The lab loads it onto the nodes; it is not
published anywhere.

The agent reads four optional settings from the ConfigMap `owlcni-config` in
`owlcni-system`, which `make lab-install` writes:

| Key | Meaning |
| --- | --- |
| `clusterCIDR` | The pod range of the whole cluster, for the NAT rules. Without it pods reach only the cluster |
| `otlpEndpoint` | Where traces go, for example `http://172.18.0.2:4318`. Empty: not exported |
| `routing` | The routing module: `static` (default) or `vxlan` |
| `failStep` | Lab switch: the step with this name fails on purpose |
