# pkg/iface: bridge, veth and netns

**Status:** design only. Built in Milestone 2.

Plumbs a pod into the node:

1. Ensure the node bridge `owl0` exists, holds the gateway address and is up.
2. Create a veth pair; move one end into the pod's netns and name it `eth0`.
3. Give `eth0` the IPAM address and a default route via the gateway.
4. Attach the host end to `owl0`.

## Transparency

Each step is a span and an event, and every netlink change records the
interface state before and after, so events show diffs (for example
`eth0: down, no address` → `eth0: up, 10.244.1.5/24`).

## Libraries

`github.com/vishvananda/netlink` and `github.com/containernetworking/plugins/pkg/ns`,
the same as the reference `bridge` plugin, so the two can be read side by side.
