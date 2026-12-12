# pkg/iface: bridge, veth and netns

**Status:** built in Milestone 2 (`pkg/iface`); steps and events since Milestone 3; address announcement since Milestone 4.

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

## As built (Milestone 2)

- `Plumber` (`plumber_linux.go`) has `EnsureBridge`, `Attach`, `Detach` and
  `Inspect`. Each carries the equivalent `ip` commands in its comment. On
  other systems a stub returns an error, so the project builds on a laptop.
- The veth pair is created on the node with its other end directly inside the
  pod's namespace, already named `eth0`. Deleting the host end removes both
  ends, which is the whole of `Detach` and of the rollback in `Attach`.
- The host end is named `owl` plus 11 hex digits of a hash of the container ID
  and the interface name. `DEL` can therefore find it without stored state.
- The bridge gets its MAC at creation: `0a:58` plus the four bytes of the
  gateway address. Left alone, a bridge takes over the lowest MAC of its ports
  and changes it as pods come and go. Setting the MAC *after* creation to the
  value it already has does not work: the kernel then never adds the bridge's
  own MAC to its forwarding table, and pods can resolve the gateway with ARP
  but get no answer to anything else.
- One JSON record per attachment in `/var/lib/owlcni/ifaces/<host veth>.json`.
  `Verify` compares a record with what `Inspect` reads from the kernel and
  returns one sentence per difference; `CHECK` reports them.
- `Attach` fails with `ErrExists` when the pod already has the interface, as
  the spec requires, and touches nothing in that case.
- Tests that need root carry the build tag `netns` (`make test-netns`).

## Steps (Milestone 3)

| Step | What changes | Object |
| --- | --- | --- |
| `iface.bridge.ensure` | create the bridge if needed, gateway address, up | bridge |
| `iface.veth.create` | create the veth pair, one end inside the pod | host veth |
| `iface.veth.plug` | plug the host end into the bridge, set it up | host veth |
| `iface.pod.address` | add the pod's address | pod interface |
| `iface.pod.up` | set the pod's interface up | pod interface |
| `iface.pod.route` | add the pod's default route | pod interface |
| `iface.pod.announce` | send a gratuitous ARP for the pod's address (Milestone 4) | pod interface |
| `iface.record.save` | write the attachment record | record file |
| `iface.veth.delete` | delete the host end, and with it the pod's end | host veth |
| `iface.record.delete` | remove the attachment record | record file |

Before and after are a `LinkState`: exists, up, MAC, MTU, master, addresses
and routes, read from the kernel around the change. A failed `ADD` shows
`iface.veth.delete` twice: once as the rollback inside `Attach`, once from the
verb's own cleanup, which finds nothing left to delete.

## Address announcement (Milestone 4)

The allocator hands out the lowest free address, so a new pod often gets the
address of a pod that just left, with another MAC. The node and the other
pods keep the old MAC in their ARP tables for up to a minute and send into
the void until then. It showed in the lab as a Service whose new backend did
not answer for the first seconds.

`iface.pod.announce` sends one gratuitous ARP from the pod's interface: a
broadcast ARP request for the pod's own address, which makes everyone who has
an entry for that address take over the new MAC (`announce_linux.go`, a raw
packet socket, 42 bytes).

The kernel can do this by itself (`arp_notify`), and the reference bridge
plugin relies on it. Here it came too early: the kernel sends when the pod's
interface comes up, but the bridge starts forwarding on the port only after
it has noticed the link, and dropped the frame. So the step waits until the
node's end of the pair reports the link as up, and then sends.
