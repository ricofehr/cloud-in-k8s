package sqlroutes

import (
	"errors"
	"fmt"
	"net/netip"
)

const (
	// Table is the routing table the replies from the public address use.
	Table = 100
	// RulePriority is the priority of the rule that selects Table, ahead of the main table.
	RulePriority = 100
)

// Plan says what to set up for the public address of an instance.
type Plan struct {
	// Interface is the pod's interface on the external network.
	Interface string
	// Address is the public address with the prefix length of the external network.
	Address netip.Prefix
	// Gateway is the router of the external network.
	Gateway netip.Addr
}

// Validate refuses a plan that cannot be applied: an address and a gateway of one IPv4 network.
func (p Plan) Validate() error {
	switch {
	case p.Interface == "":
		return errors.New("the plan names no interface")
	case !p.Address.IsValid() || !p.Address.Addr().Is4():
		return fmt.Errorf("address %s is not an IPv4 address with a prefix length", p.Address)
	case !p.Gateway.IsValid() || !p.Address.Contains(p.Gateway):
		return fmt.Errorf("gateway %s is not in the network %s of the address", p.Gateway, p.Address.Masked())
	}
	return nil
}

// Route is a route of a routing table. It is on-link when Gateway is not set.
type Route struct {
	Table       int
	Interface   string
	Destination netip.Prefix
	Gateway     netip.Addr
}

// Network is what the kernel of the pod is asked to do. Every call may be repeated: it leaves
// what is in place as it is.
type Network interface {
	SetUp(iface string) error
	AddAddress(iface string, address netip.Prefix) error
	AddRoute(route Route) error
	// AddRule sends the traffic that comes from a source through a table.
	AddRule(source netip.Addr, table, priority int) error
	// Announce tells the neighbours of the interface that the address is now its own.
	Announce(iface string, address netip.Addr) error
}

// Apply gives the interface its address, then routes the replies from that address through the
// table: the network of the address is on-link and everything else goes through the gateway.
// The neighbours are told last, once the address answers.
func Apply(network Network, plan Plan) error {
	if err := plan.Validate(); err != nil {
		return fmt.Errorf("check the plan for the public address: %w", err)
	}
	address := plan.Address.Addr()
	steps := []struct {
		what string
		run  func() error
	}{
		{"bring up " + plan.Interface, func() error { return network.SetUp(plan.Interface) }},
		{"add " + plan.Address.String() + " to " + plan.Interface, func() error { return network.AddAddress(plan.Interface, plan.Address) }},
		{"route the external network in table " + fmt.Sprint(Table), func() error {
			return network.AddRoute(Route{Table: Table, Interface: plan.Interface, Destination: plan.Address.Masked()})
		}},
		{"route the default of table " + fmt.Sprint(Table) + " through " + plan.Gateway.String(), func() error {
			return network.AddRoute(Route{Table: Table, Interface: plan.Interface, Destination: netip.PrefixFrom(netip.IPv4Unspecified(), 0), Gateway: plan.Gateway})
		}},
		{"send the replies from " + address.String() + " through table " + fmt.Sprint(Table), func() error {
			return network.AddRule(address, Table, RulePriority)
		}},
		{"announce " + address.String(), func() error { return network.Announce(plan.Interface, address) }},
	}
	for _, step := range steps {
		if err := step.run(); err != nil {
			return fmt.Errorf("%s: %w", step.what, err)
		}
	}
	return nil
}
