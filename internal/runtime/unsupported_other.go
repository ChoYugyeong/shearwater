//go:build !linux

package runtime

import (
	"errors"
	"net"
)

// ErrLinuxOnly is returned by everything that programs the Linux kernel.
// On other systems sw only talks to a server or to Docker Compose.
var ErrLinuxOnly = errors.New("the Shearwater runtime needs Linux")

func (o *Overlay) Ensure() (net.HardwareAddr, error) { return nil, ErrLinuxOnly }

func (o *Overlay) SetPeers([]Peer) error { return ErrLinuxOnly }
