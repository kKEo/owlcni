# pkg/policy: NetworkPolicy (optional)

**Status:** not built. It was the optional part of Milestone 6 and was left out.

A basic NetworkPolicy module using nftables, added only once pod networking is
solid. Policy roughly doubles the dataplane, so it is learned last. Each rule
it installs will be an event, like every other side effect.
