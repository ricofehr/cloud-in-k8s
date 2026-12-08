package compute

import (
	"cmp"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

// Direction is the direction of the connections a firewall rule applies to.
type Direction string

const (
	Ingress Direction = "INGRESS"
	Egress  Direction = "EGRESS"
)

const (
	// DefaultPriority is the priority of a rule created without one.
	DefaultPriority = 1000
	maxPriority     = 65535
	// MaxPriorities is how many distinct priorities the rules of one network may use: the
	// backend ranks rules on 200 levels, each priority takes two (deny before allow) and the
	// last level is the implied egress rule.
	MaxPriorities = 99
	// ImpliedRank is the rank of the implied allow-all egress rule, below every other rule.
	ImpliedRank = 200

	anyRange = "0.0.0.0/0"
	maxPort  = 65535

	// Size limits of one rule. A rule becomes one backend rule per protocol and port range and
	// per range or source tag, so its size is bounded before it is stored.
	MaxEntriesPerRule  = 32
	MaxPortsPerEntry   = 32
	MaxRangesPerRule   = 256
	MaxSourceTags      = 30
	MaxTargetTags      = 70
	MaxExpandedPerRule = 512
	// Size limits of the firewall of one network: the tags its rules name, each of which gets
	// a security group, and the backend rules one security group holds.
	MaxTagsPerNetwork = 64
	MaxRulesPerGroup  = 2000

	ProtocolAll  = "all"
	ProtocolTCP  = "tcp"
	ProtocolUDP  = "udp"
	ProtocolICMP = "icmp"
)

// ProtocolPorts is one entry of a rule: a protocol and, for TCP and UDP, optional ports.
type ProtocolPorts struct {
	Protocol string
	// Ports are written "80" or "8000-8100".
	Ports []string
}

// Firewall is a firewall rule of a network.
type Firewall struct {
	Meta
	Network           string
	Direction         Direction
	Priority          int
	Allowed           []ProtocolPorts
	Denied            []ProtocolPorts
	SourceRanges      []string
	DestinationRanges []string
	SourceTags        []string
	TargetTags        []string
	Disabled          bool
}

// NewFirewall returns a rule holding the defaults of the fields a caller may leave out.
func NewFirewall() Firewall {
	return Firewall{Direction: Ingress, Priority: DefaultPriority}
}

var protocolNumbers = map[string]string{"1": ProtocolICMP, "6": ProtocolTCP, "17": ProtocolUDP}

// Normalize applies the remaining defaults of a rule and validates it.
func (f *Firewall) Normalize() error {
	if err := ValidateName(f.Name); err != nil {
		return err
	}
	if f.Direction == "" {
		f.Direction = Ingress
	}
	if f.Direction != Ingress && f.Direction != Egress {
		return apierror.New(apierror.InvalidArgument, "direction must be INGRESS or EGRESS")
	}
	if f.Priority < 0 || f.Priority > maxPriority {
		return apierror.New(apierror.InvalidArgument, "priority must be between 0 and %d", maxPriority)
	}
	if (len(f.Allowed) == 0) == (len(f.Denied) == 0) {
		return apierror.New(apierror.InvalidArgument, "a firewall rule holds either allowed or denied entries, and not both")
	}
	if err := f.checkSize(); err != nil {
		return err
	}
	for _, entries := range [][]ProtocolPorts{f.Allowed, f.Denied} {
		if err := normalizeEntries(entries); err != nil {
			return err
		}
	}
	if err := f.normalizeEndpoints(); err != nil {
		return err
	}
	for _, tag := range slices.Concat(f.SourceTags, f.TargetTags) {
		if !ValidName(tag) {
			return apierror.New(apierror.InvalidArgument, "tag %q is not a valid name", tag)
		}
	}
	return nil
}

func tooMany(what string, count, limit int) error {
	if count > limit {
		return apierror.New(apierror.InvalidArgument, "a firewall rule holds at most %d %s on this platform, not %d", limit, what, count)
	}
	return nil
}

// checkSize bounds a rule and what it expands to, before anything is computed from it.
func (f *Firewall) checkSize() error {
	entries := slices.Concat(f.Allowed, f.Denied)
	portRangeCount := 0
	for _, entry := range entries {
		if err := tooMany("ports per protocol", len(entry.Ports), MaxPortsPerEntry); err != nil {
			return err
		}
		portRangeCount += max(len(entry.Ports), 1)
	}
	remotes := max(len(f.SourceRanges)+len(f.DestinationRanges)+len(f.SourceTags), 1)
	return firstError(
		tooMany("protocol entries", len(entries), MaxEntriesPerRule),
		tooMany("source ranges", len(f.SourceRanges), MaxRangesPerRule),
		tooMany("destination ranges", len(f.DestinationRanges), MaxRangesPerRule),
		tooMany("source tags", len(f.SourceTags), MaxSourceTags),
		tooMany("target tags", len(f.TargetTags), MaxTargetTags),
		tooMany("combinations of port range and source or destination", portRangeCount*remotes, MaxExpandedPerRule),
	)
}

func firstError(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func (f *Firewall) normalizeEndpoints() error {
	if f.Direction == Egress {
		if len(f.SourceRanges) > 0 || len(f.SourceTags) > 0 {
			return apierror.New(apierror.InvalidArgument, "an egress rule cannot hold source ranges or source tags")
		}
		if len(f.DestinationRanges) == 0 {
			f.DestinationRanges = []string{anyRange}
		}
	} else {
		if len(f.DestinationRanges) > 0 {
			return apierror.New(apierror.InvalidArgument, "an ingress rule cannot hold destination ranges")
		}
		if len(f.SourceRanges) == 0 && len(f.SourceTags) == 0 {
			f.SourceRanges = []string{anyRange}
		}
	}
	for _, ranges := range [][]string{f.SourceRanges, f.DestinationRanges} {
		for i, raw := range ranges {
			normalized, err := normalizeFirewallRange(raw)
			if err != nil {
				return err
			}
			ranges[i] = normalized
		}
	}
	return nil
}

func normalizeFirewallRange(raw string) (string, error) {
	prefix, err := netip.ParsePrefix(raw)
	if err != nil {
		address, addressErr := netip.ParseAddr(raw)
		if addressErr != nil {
			return "", apierror.New(apierror.InvalidArgument, "%q is not a valid IP range", raw)
		}
		prefix = netip.PrefixFrom(address, address.BitLen())
	}
	if !prefix.Addr().Is4() {
		return "", apierror.New(apierror.Unimplemented, "IPv6 range %s: IPv6 is not supported by this platform", raw)
	}
	if prefix != prefix.Masked() {
		return "", apierror.New(apierror.InvalidArgument, "%s has host bits set, did you mean %s", raw, prefix.Masked())
	}
	return prefix.String(), nil
}

func normalizeEntries(entries []ProtocolPorts) error {
	for i := range entries {
		protocol := strings.ToLower(entries[i].Protocol)
		if name, isNumber := protocolNumbers[protocol]; isNumber {
			protocol = name
		}
		switch protocol {
		case ProtocolTCP, ProtocolUDP:
			for _, ports := range entries[i].Ports {
				if _, _, err := parsePorts(ports); err != nil {
					return err
				}
			}
		case ProtocolAll, ProtocolICMP:
			if len(entries[i].Ports) > 0 {
				return apierror.New(apierror.InvalidArgument, "ports are only valid with tcp and udp, not with %s", protocol)
			}
		default:
			return apierror.New(apierror.Unimplemented,
				"protocol %q: only tcp, udp, icmp and all are supported by this platform", entries[i].Protocol)
		}
		entries[i].Protocol = protocol
	}
	return nil
}

func parsePorts(raw string) (low, high int, err error) {
	invalid := apierror.New(apierror.InvalidArgument, "ports %q must be a port or a range low-high, between 1 and %d", raw, maxPort)
	first, last, isRange := strings.Cut(raw, "-")
	low, lowErr := strconv.Atoi(first)
	high, highErr := low, error(nil)
	if isRange {
		high, highErr = strconv.Atoi(last)
	}
	if lowErr != nil || highErr != nil || low < 1 || high > maxPort || low > high {
		return 0, 0, invalid
	}
	return low, high, nil
}

// CheckNetworkRules refuses a set of rules of one network that the backend cannot carry: more
// distinct priorities than it can rank, more tags than the network may have security groups,
// or more backend rules than one security group may hold.
func CheckNetworkRules(rules []Firewall) error {
	if len(priorityRanks(rules)) > MaxPriorities {
		return apierror.New(apierror.InvalidArgument,
			"the firewall rules of one network can use at most %d distinct priorities on this platform", MaxPriorities)
	}
	plan := PlanSecurity(rules)
	if len(plan.Tags) > MaxTagsPerNetwork {
		return apierror.New(apierror.InvalidArgument,
			"the firewall rules of one network can name at most %d distinct tags on this platform", MaxTagsPerNetwork)
	}
	oversized := len(plan.Base) > MaxRulesPerGroup
	for _, tagRules := range plan.Tags {
		oversized = oversized || len(tagRules) > MaxRulesPerGroup
	}
	if oversized {
		return apierror.New(apierror.InvalidArgument,
			"the firewall rules of this network expand to more than %d rules for the same workloads; use fewer or broader rules", MaxRulesPerGroup)
	}
	return nil
}

func priorityRanks(rules []Firewall) map[int]int {
	var priorities []int
	for _, rule := range rules {
		priorities = append(priorities, rule.Priority)
	}
	slices.Sort(priorities)
	priorities = slices.Compact(priorities)
	ranks := make(map[int]int, len(priorities))
	for position, priority := range priorities {
		ranks[priority] = position
	}
	return ranks
}

// SecurityRule is one rule of a security group of the backend.
type SecurityRule struct {
	Ingress bool
	// Rank orders rules across the groups of a network: the lowest rank decides.
	Rank     int
	Allow    bool
	Protocol string
	// PortMin and PortMax bound the destination ports; zero for protocols without ports.
	PortMin int
	PortMax int
	// The remote end is an address range or the members of the group of a tag.
	RemoteRange string
	RemoteTag   string
}

// SecurityPlan is the firewall of one network as security groups: one every port of the
// network joins, and one per tag that the ports of instances carrying it join as well.
type SecurityPlan struct {
	Base []SecurityRule
	Tags map[string][]SecurityRule
}

// PlanSecurity translates the firewall rules of one network. Every tag a rule names, as
// target or as source, gets a group, even an empty one.
func PlanSecurity(rules []Firewall) SecurityPlan {
	plan := SecurityPlan{
		Base: []SecurityRule{{Rank: ImpliedRank, Allow: true, Protocol: ProtocolAll, RemoteRange: anyRange}},
		Tags: map[string][]SecurityRule{},
	}
	ranks := priorityRanks(rules)
	for _, rule := range rules {
		for _, tag := range slices.Concat(rule.SourceTags, rule.TargetTags) {
			if _, known := plan.Tags[tag]; !known {
				plan.Tags[tag] = nil
			}
		}
		if rule.Disabled {
			continue
		}
		expanded := expand(rule, ranks[rule.Priority])
		if len(rule.TargetTags) == 0 {
			plan.Base = append(plan.Base, expanded...)
		}
		for _, tag := range rule.TargetTags {
			plan.Tags[tag] = append(plan.Tags[tag], expanded...)
		}
	}
	sortRules(plan.Base)
	for _, tagRules := range plan.Tags {
		sortRules(tagRules)
	}
	return plan
}

// expand turns one firewall rule into security group rules: one per protocol and port range
// and per remote end. A deny rule ranks just before an allow rule of the same priority.
func expand(rule Firewall, position int) []SecurityRule {
	entries, allow, rank := rule.Denied, false, 2*position+1
	if len(rule.Allowed) > 0 {
		entries, allow, rank = rule.Allowed, true, 2*position+2
	}
	var remotes []SecurityRule
	for _, remoteRange := range slices.Concat(rule.SourceRanges, rule.DestinationRanges) {
		remotes = append(remotes, SecurityRule{RemoteRange: remoteRange})
	}
	for _, tag := range rule.SourceTags {
		remotes = append(remotes, SecurityRule{RemoteTag: tag})
	}
	var expanded []SecurityRule
	for _, entry := range entries {
		for _, ports := range portRanges(entry) {
			for _, remote := range remotes {
				remote.Ingress, remote.Rank, remote.Allow = rule.Direction == Ingress, rank, allow
				remote.Protocol, remote.PortMin, remote.PortMax = entry.Protocol, ports[0], ports[1]
				expanded = append(expanded, remote)
			}
		}
	}
	return expanded
}

func portRanges(entry ProtocolPorts) [][2]int {
	if entry.Protocol != ProtocolTCP && entry.Protocol != ProtocolUDP {
		return [][2]int{{0, 0}}
	}
	if len(entry.Ports) == 0 {
		return [][2]int{{1, maxPort}}
	}
	ranges := make([][2]int, 0, len(entry.Ports))
	for _, ports := range entry.Ports {
		// Ports were validated when the rule was written.
		low, high, _ := parsePorts(ports)
		ranges = append(ranges, [2]int{low, high})
	}
	return ranges
}

func sortRules(rules []SecurityRule) {
	slices.SortFunc(rules, func(a, b SecurityRule) int {
		return cmp.Or(
			cmp.Compare(a.Rank, b.Rank), cmp.Compare(a.Protocol, b.Protocol), cmp.Compare(a.PortMin, b.PortMin),
			cmp.Compare(a.PortMax, b.PortMax), cmp.Compare(a.RemoteRange, b.RemoteRange), cmp.Compare(a.RemoteTag, b.RemoteTag),
			boolCompare(a.Ingress, b.Ingress),
		)
	})
}

func boolCompare(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}
