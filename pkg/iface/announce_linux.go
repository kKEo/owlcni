package iface

import (
	"encoding/binary"
	"fmt"
	"net"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

// announce sends one gratuitous ARP for ip out of link: an ARP request,
// broadcast to everyone on the segment, that asks for ip and names ip as its
// own sender. Nobody answers it. Its use is the sender pair it carries, "ip
// is at this MAC", which every host that has an ARP entry for ip takes over.
//
// It must run inside the network namespace of link.
func announce(link netlink.Link, ip net.IP) error {
	mac := link.Attrs().HardwareAddr
	ip4 := ip.To4()
	if len(mac) != 6 || ip4 == nil {
		return fmt.Errorf("need a 6-byte MAC and an IPv4 address, got %q and %q", mac, ip)
	}
	broadcast := []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}

	frame := make([]byte, 0, 42)
	// Ethernet header: to everyone, from the pod, payload is ARP.
	frame = append(frame, broadcast...)
	frame = append(frame, mac...)
	frame = binary.BigEndian.AppendUint16(frame, unix.ETH_P_ARP)
	// ARP: Ethernet (1) carrying IPv4, 6-byte and 4-byte addresses, request (1).
	frame = binary.BigEndian.AppendUint16(frame, 1)
	frame = binary.BigEndian.AppendUint16(frame, unix.ETH_P_IP)
	frame = append(frame, 6, 4)
	frame = binary.BigEndian.AppendUint16(frame, 1)
	frame = append(frame, mac...)       // sender MAC
	frame = append(frame, ip4...)       // sender IP
	frame = append(frame, broadcast...) // target MAC: not known, by convention
	frame = append(frame, ip4...)       // target IP: the same address

	// A packet socket sends the frame as it is, below IP.
	proto := htons(unix.ETH_P_ARP)
	fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_RAW|unix.SOCK_CLOEXEC, int(proto))
	if err != nil {
		return fmt.Errorf("open a packet socket: %w", err)
	}
	defer func() { _ = unix.Close(fd) }()
	to := &unix.SockaddrLinklayer{Protocol: proto, Ifindex: link.Attrs().Index, Halen: 6}
	copy(to.Addr[:], broadcast)
	if err := unix.Sendto(fd, frame, 0, to); err != nil {
		return fmt.Errorf("send the ARP frame: %w", err)
	}
	return nil
}

// htons converts a 16-bit number to network byte order, which packet sockets
// want for the protocol.
func htons(v uint16) uint16 { return v<<8 | v>>8 }
