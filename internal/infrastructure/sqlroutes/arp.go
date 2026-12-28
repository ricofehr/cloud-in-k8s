package sqlroutes

import (
	"net"
	"net/netip"
)

const (
	etherTypeARP = 0x0806
	arpRequest   = 1
	arpLength    = 28
	frameLength  = 14 + arpLength
)

// gratuitousARP builds the frame that announces an address: a broadcast ARP request in which
// the sender and the target are the address itself, which makes the neighbours replace the
// hardware address they hold for it. A pod that replaces another one at the same address has
// a new hardware address, and the router would otherwise go on sending to the old one.
func gratuitousARP(hardware net.HardwareAddr, address netip.Addr) []byte {
	frame := make([]byte, frameLength)
	copy(frame[0:6], net.HardwareAddr{0xff, 0xff, 0xff, 0xff, 0xff, 0xff})
	copy(frame[6:12], hardware)
	frame[12], frame[13] = etherTypeARP>>8, etherTypeARP&0xff
	arp := frame[14:]
	arp[0], arp[1] = 0, 1 // Ethernet
	arp[2], arp[3] = 0x08, 0x00
	arp[4], arp[5] = 6, 4
	arp[6], arp[7] = 0, arpRequest
	copy(arp[8:14], hardware)
	ip := address.As4()
	copy(arp[14:18], ip[:])
	// The target hardware address is unknown: arp[18:24] stays zero.
	copy(arp[24:28], ip[:])
	return frame
}
