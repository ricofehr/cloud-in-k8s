//go:build !linux

package sqlroutes

import (
	"errors"
	"net/netip"
)

// Kernel applies a plan to the network namespace the process runs in. Only Linux offers what it
// needs; elsewhere every call fails.
type Kernel struct{}

var _ Network = Kernel{}

var errUnsupported = errors.New("setting up routes is only supported on Linux")

func (Kernel) SetUp(string) error                    { return errUnsupported }
func (Kernel) AddAddress(string, netip.Prefix) error { return errUnsupported }
func (Kernel) AddRoute(Route) error                  { return errUnsupported }
func (Kernel) AddRule(netip.Addr, int, int) error    { return errUnsupported }
func (Kernel) Announce(string, netip.Addr) error     { return errUnsupported }
