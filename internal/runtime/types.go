package runtime

// Data types shared by the Linux kernel programming in the *_linux.go files
// and by the platform-independent packages that compile plans for it. They
// live here so that sw also builds for macOS, where only the commands that
// talk to a server or to Docker Compose work.

import (
	"net"
	"net/netip"
)

// OverlayName is the name of this node's VXLAN device.
const OverlayName = "sw-vxlan0"

// NetpolPlan is the compiled node-local NetworkPolicy state for one node's
// PodCIDR. HasPolicies reports whether any NetworkPolicy object exists in the
// cluster; Pods holds only local Pods isolated for ingress and/or egress.
type NetpolPlan struct {
	HasPolicies bool
	Pods        []PodNetpol
}

// PodNetpol holds the compiled allow lists for one local Pod.
type PodNetpol struct {
	IP              netip.Addr
	IngressIsolated bool
	Ingress         []NetpolRule
	EgressIsolated  bool
	Egress          []NetpolRule
}

// NetpolRule is one allowed traffic tuple.
//   - Peer 0.0.0.0/0 matches any IPv4 peer (no -s/-d match is emitted).
//   - Protocol "" matches any protocol and port; "TCP" or "UDP" restricts it.
//   - Port 0 matches all ports of Protocol; EndPort > Port matches Port..EndPort.
type NetpolRule struct {
	Peer     netip.Prefix
	Protocol string
	Port     uint16
	EndPort  uint16
}

type ServiceBackend struct {
	UID     string
	Address netip.AddrPort
}

type ServiceRoute struct {
	UID      string
	Address  netip.AddrPort
	Backends []ServiceBackend
}

// Peer is another node's end of the overlay.
type Peer struct {
	PodCIDR netip.Prefix     // that node's /24
	NodeIP  netip.Addr       // where its VXLAN packets go
	MAC     net.HardwareAddr // its VXLAN device's address
}

// Overlay is this node's VXLAN device.
type Overlay struct {
	LocalIP netip.Addr   // this node's underlay address
	PodCIDR netip.Prefix // this node's /24; its network address goes on the device
}
