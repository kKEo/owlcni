# The image of the OwlCNI agent. It also carries the plugin binary, which the
# agent copies onto the node when it starts.
#
# The binaries are built outside, by `make image` (a cross-build with the Go
# on your machine is much faster than a build inside the container tool):
#   bin/linux-<arch>/owlcni-agent and bin/linux-<arch>/owlcni
FROM docker.io/library/alpine:3.22

# nft writes the agent's NAT rules. Alpine's own tools (ip, cat, ls, wget)
# make `kubectl exec` into the agent useful for looking around the node.
RUN apk add --no-cache nftables

ARG TARGETARCH
COPY bin/linux-${TARGETARCH}/owlcni-agent /usr/local/bin/owlcni-agent
COPY bin/linux-${TARGETARCH}/owlcni /opt/owlcni/bin/owlcni

ENTRYPOINT ["/usr/local/bin/owlcni-agent"]
