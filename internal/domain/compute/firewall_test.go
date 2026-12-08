package compute

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

func rule(name string, change func(*Firewall)) Firewall {
	firewall := NewFirewall()
	firewall.Name, firewall.Network = name, "net-a"
	firewall.Allowed = []ProtocolPorts{{Protocol: "tcp", Ports: []string{"80"}}}
	if change != nil {
		change(&firewall)
	}
	return firewall
}

func normalized(t *testing.T, name string, change func(*Firewall)) Firewall {
	t.Helper()
	firewall := rule(name, change)
	if err := firewall.Normalize(); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return firewall
}

func TestFirewallDefaults(t *testing.T) {
	ingress := normalized(t, "minimal", nil)
	if ingress.Priority != 1000 || ingress.Direction != Ingress || !reflect.DeepEqual(ingress.SourceRanges, []string{"0.0.0.0/0"}) {
		t.Errorf("ingress defaults: %+v", ingress)
	}
	egress := normalized(t, "egress", func(f *Firewall) { f.Direction = Egress })
	if !reflect.DeepEqual(egress.DestinationRanges, []string{"0.0.0.0/0"}) || len(egress.SourceRanges) != 0 {
		t.Errorf("egress defaults: %+v", egress)
	}
	tagged := normalized(t, "tagged", func(f *Firewall) { f.SourceTags = []string{"web"} })
	if len(tagged.SourceRanges) != 0 {
		t.Errorf("a rule with source tags got a default range: %+v", tagged)
	}
	numeric := normalized(t, "numeric", func(f *Firewall) {
		f.Allowed = []ProtocolPorts{{Protocol: "6"}, {Protocol: "ICMP"}}
		f.SourceRanges = []string{"10.0.0.7"}
	})
	if numeric.Allowed[0].Protocol != "tcp" || numeric.Allowed[1].Protocol != "icmp" || numeric.SourceRanges[0] != "10.0.0.7/32" {
		t.Errorf("normalization: %+v", numeric)
	}
}

func TestFirewallValidation(t *testing.T) {
	cases := map[string]struct {
		change func(*Firewall)
		want   apierror.Status
	}{
		"bad name":               {func(f *Firewall) { f.Name = "Bad_Name" }, apierror.InvalidArgument},
		"allowed and denied":     {func(f *Firewall) { f.Denied = f.Allowed }, apierror.InvalidArgument},
		"neither":                {func(f *Firewall) { f.Allowed = nil }, apierror.InvalidArgument},
		"priority too high":      {func(f *Firewall) { f.Priority = 65536 }, apierror.InvalidArgument},
		"negative priority":      {func(f *Firewall) { f.Priority = -1 }, apierror.InvalidArgument},
		"direction":              {func(f *Firewall) { f.Direction = "SIDEWAYS" }, apierror.InvalidArgument},
		"ports on icmp":          {func(f *Firewall) { f.Allowed = []ProtocolPorts{{Protocol: "icmp", Ports: []string{"80"}}} }, apierror.InvalidArgument},
		"ports on all":           {func(f *Firewall) { f.Allowed = []ProtocolPorts{{Protocol: "all", Ports: []string{"80"}}} }, apierror.InvalidArgument},
		"port zero":              {func(f *Firewall) { f.Allowed[0].Ports = []string{"0"} }, apierror.InvalidArgument},
		"port too high":          {func(f *Firewall) { f.Allowed[0].Ports = []string{"65536"} }, apierror.InvalidArgument},
		"reversed port range":    {func(f *Firewall) { f.Allowed[0].Ports = []string{"90-80"} }, apierror.InvalidArgument},
		"port words":             {func(f *Firewall) { f.Allowed[0].Ports = []string{"http"} }, apierror.InvalidArgument},
		"range with host bits":   {func(f *Firewall) { f.SourceRanges = []string{"10.0.0.1/24"} }, apierror.InvalidArgument},
		"range nonsense":         {func(f *Firewall) { f.SourceRanges = []string{"everywhere"} }, apierror.InvalidArgument},
		"bad tag":                {func(f *Firewall) { f.TargetTags = []string{"Web"} }, apierror.InvalidArgument},
		"source on egress":       {func(f *Firewall) { f.Direction, f.SourceRanges = Egress, []string{"10.0.0.0/8"} }, apierror.InvalidArgument},
		"source tag on egress":   {func(f *Firewall) { f.Direction, f.SourceTags = Egress, []string{"web"} }, apierror.InvalidArgument},
		"destination on ingress": {func(f *Firewall) { f.DestinationRanges = []string{"10.0.0.0/8"} }, apierror.InvalidArgument},
		"sctp":                   {func(f *Firewall) { f.Allowed = []ProtocolPorts{{Protocol: "sctp"}} }, apierror.Unimplemented},
		"protocol number":        {func(f *Firewall) { f.Allowed = []ProtocolPorts{{Protocol: "50"}} }, apierror.Unimplemented},
		"ipv6 range":             {func(f *Firewall) { f.SourceRanges = []string{"fd00::/64"} }, apierror.Unimplemented},
	}
	for name, tc := range cases {
		firewall := rule("rule-a", tc.change)
		if err := firewall.Normalize(); !apierror.Is(err, tc.want) {
			t.Errorf("%s: got %v, want %s", name, err, tc.want)
		}
	}
	sctp := rule("rule-a", func(f *Firewall) { f.Allowed = []ProtocolPorts{{Protocol: "sctp"}} })
	if err := sctp.Normalize(); err == nil || !strings.Contains(err.Error(), "sctp") {
		t.Errorf("the refusal must name the protocol: %v", err)
	}
}

func TestFirewallSizeLimits(t *testing.T) {
	many := func(count int, format string) []string {
		values := make([]string, count)
		for i := range values {
			values[i] = fmt.Sprintf(format, i/250, i%250)
		}
		return values
	}
	entries := func(count int) []ProtocolPorts {
		list := make([]ProtocolPorts, count)
		for i := range list {
			list[i] = ProtocolPorts{Protocol: "tcp", Ports: []string{"80"}}
		}
		return list
	}
	atLimit := rule("at-limit", func(f *Firewall) {
		f.Allowed = []ProtocolPorts{{Protocol: "tcp", Ports: []string{"80", "443"}}}
		f.SourceRanges = many(MaxRangesPerRule, "10.%d.%d.0/24")
		f.TargetTags = many(MaxTargetTags, "tag-%d-%d")
	})
	if err := atLimit.Normalize(); err != nil {
		t.Errorf("a rule at its limits is refused: %v", err)
	}
	for name, change := range map[string]func(*Firewall){
		"protocol entries":   func(f *Firewall) { f.Allowed = entries(MaxEntriesPerRule + 1) },
		"ports per protocol": func(f *Firewall) { f.Allowed[0].Ports = many(MaxPortsPerEntry+1, "1%d%02d") },
		"source ranges":      func(f *Firewall) { f.SourceRanges = many(MaxRangesPerRule+1, "10.%d.%d.0/24") },
		"destination ranges": func(f *Firewall) {
			f.Direction, f.DestinationRanges = Egress, many(MaxRangesPerRule+1, "10.%d.%d.0/24")
		},
		"source tags": func(f *Firewall) { f.SourceTags = many(MaxSourceTags+1, "tag-%d-%d") },
		"target tags": func(f *Firewall) { f.TargetTags = many(MaxTargetTags+1, "tag-%d-%d") },
		"combinations": func(f *Firewall) {
			f.Allowed = []ProtocolPorts{{Protocol: "tcp", Ports: many(MaxPortsPerEntry, "1%d%02d")}}
			f.SourceRanges = many(MaxExpandedPerRule/MaxPortsPerEntry+1, "10.%d.%d.0/24")
		},
	} {
		oversized := rule("oversized", change)
		if err := oversized.Normalize(); !apierror.Is(err, apierror.InvalidArgument) || !strings.Contains(err.Error(), "at most") {
			t.Errorf("%s: got %v, want a refusal naming the limit", name, err)
		}
	}
}

func TestNetworkRuleLimits(t *testing.T) {
	var tagged []Firewall
	for i := range MaxTagsPerNetwork {
		tagged = append(tagged, normalized(t, "tagged", func(f *Firewall) { f.TargetTags = []string{fmt.Sprintf("tag-%d", i)} }))
	}
	if err := CheckNetworkRules(tagged); err != nil {
		t.Errorf("%d tags refused: %v", MaxTagsPerNetwork, err)
	}
	extra := normalized(t, "extra", func(f *Firewall) { f.SourceTags = []string{"one-more"} })
	if err := CheckNetworkRules(append(tagged, extra)); !apierror.Is(err, apierror.InvalidArgument) || !strings.Contains(err.Error(), "tags") {
		t.Errorf("one tag too many: got %v", err)
	}

	var wide []Firewall
	for i := range MaxRulesPerGroup/MaxRangesPerRule + 1 {
		wide = append(wide, normalized(t, "wide", func(f *Firewall) {
			f.SourceRanges = make([]string, MaxRangesPerRule)
			for j := range f.SourceRanges {
				f.SourceRanges[j] = fmt.Sprintf("10.%d.%d.0/24", i, j)
			}
		}))
	}
	if err := CheckNetworkRules(wide[:len(wide)-1]); err != nil {
		t.Errorf("a group within its limit refused: %v", err)
	}
	if err := CheckNetworkRules(wide); !apierror.Is(err, apierror.InvalidArgument) || !strings.Contains(err.Error(), "expand") {
		t.Errorf("a group past its limit: got %v", err)
	}
}

func TestPriorityBudget(t *testing.T) {
	var rules []Firewall
	for priority := range MaxPriorities {
		rules = append(rules, rule("r", func(f *Firewall) { f.Priority = priority }))
	}
	if err := CheckNetworkRules(append(rules, rule("same", func(f *Firewall) { f.Priority = 5 }))); err != nil {
		t.Errorf("99 distinct priorities refused: %v", err)
	}
	err := CheckNetworkRules(append(rules, rule("extra", func(f *Firewall) { f.Priority = 5000 })))
	if !apierror.Is(err, apierror.InvalidArgument) || !strings.Contains(err.Error(), "99") {
		t.Errorf("hundredth priority: got %v", err)
	}
}

var impliedEgress = SecurityRule{Rank: ImpliedRank, Allow: true, Protocol: "all", RemoteRange: "0.0.0.0/0"}

func TestPlanSecurityWithoutRules(t *testing.T) {
	plan := PlanSecurity(nil)
	if !reflect.DeepEqual(plan.Base, []SecurityRule{impliedEgress}) || len(plan.Tags) != 0 {
		t.Errorf("a network without rules allows egress and nothing else: %+v", plan)
	}
}

func TestPlanSecurityRanks(t *testing.T) {
	plan := PlanSecurity([]Firewall{
		normalized(t, "allow-web", nil),
		normalized(t, "deny-a", func(f *Firewall) {
			f.Priority, f.Allowed = 900, nil
			f.Denied = []ProtocolPorts{{Protocol: "tcp", Ports: []string{"80"}}}
			f.SourceRanges = []string{"10.10.0.5/32"}
		}),
		normalized(t, "deny-tie", func(f *Firewall) {
			f.Allowed, f.Denied = nil, []ProtocolPorts{{Protocol: "udp", Ports: []string{"53"}}}
		}),
		normalized(t, "disabled", func(f *Firewall) { f.Priority, f.Disabled = 10, true }),
	})
	want := []SecurityRule{
		// Priority 10 is ranked although its rule is disabled, so enabling it moves nothing else.
		{Ingress: true, Rank: 3, Protocol: "tcp", PortMin: 80, PortMax: 80, RemoteRange: "10.10.0.5/32"},
		{Ingress: true, Rank: 5, Protocol: "udp", PortMin: 53, PortMax: 53, RemoteRange: "0.0.0.0/0"},
		{Ingress: true, Rank: 6, Allow: true, Protocol: "tcp", PortMin: 80, PortMax: 80, RemoteRange: "0.0.0.0/0"},
		impliedEgress,
	}
	if !reflect.DeepEqual(plan.Base, want) {
		t.Errorf("base group:\n got %+v\nwant %+v", plan.Base, want)
	}
}

func TestPlanSecurityTags(t *testing.T) {
	plan := PlanSecurity([]Firewall{
		normalized(t, "web", func(f *Firewall) { f.TargetTags = []string{"web", "edge"} }),
		normalized(t, "db", func(f *Firewall) {
			f.Allowed = []ProtocolPorts{{Protocol: "tcp", Ports: []string{"5432", "6432-6440"}}}
			f.TargetTags, f.SourceTags, f.SourceRanges = []string{"db"}, []string{"web"}, []string{"10.9.0.0/16"}
		}),
		normalized(t, "out", func(f *Firewall) {
			f.Direction, f.Allowed, f.Denied = Egress, nil, []ProtocolPorts{{Protocol: "all"}}
			f.DestinationRanges, f.TargetTags = []string{"203.0.113.0/24"}, []string{"db"}
		}),
		normalized(t, "source-only", func(f *Firewall) { f.SourceTags, f.Disabled = []string{"batch"}, true }),
	})
	if !reflect.DeepEqual(plan.Base, []SecurityRule{impliedEgress}) {
		t.Errorf("rules with target tags must stay out of the base group: %+v", plan.Base)
	}
	web := []SecurityRule{{Ingress: true, Rank: 2, Allow: true, Protocol: "tcp", PortMin: 80, PortMax: 80, RemoteRange: "0.0.0.0/0"}}
	if !reflect.DeepEqual(plan.Tags["web"], web) || !reflect.DeepEqual(plan.Tags["edge"], web) {
		t.Errorf("web and edge groups: %+v / %+v", plan.Tags["web"], plan.Tags["edge"])
	}
	db := []SecurityRule{
		{Rank: 1, Protocol: "all", RemoteRange: "203.0.113.0/24"},
		{Ingress: true, Rank: 2, Allow: true, Protocol: "tcp", PortMin: 5432, PortMax: 5432, RemoteTag: "web"},
		{Ingress: true, Rank: 2, Allow: true, Protocol: "tcp", PortMin: 5432, PortMax: 5432, RemoteRange: "10.9.0.0/16"},
		{Ingress: true, Rank: 2, Allow: true, Protocol: "tcp", PortMin: 6432, PortMax: 6440, RemoteTag: "web"},
		{Ingress: true, Rank: 2, Allow: true, Protocol: "tcp", PortMin: 6432, PortMax: 6440, RemoteRange: "10.9.0.0/16"},
	}
	if !reflect.DeepEqual(plan.Tags["db"], db) {
		t.Errorf("db group:\n got %+v\nwant %+v", plan.Tags["db"], db)
	}
	if rules, known := plan.Tags["batch"]; !known || len(rules) != 0 {
		t.Errorf("a tag only named by a disabled rule still gets an empty group: %+v, %v", rules, known)
	}
}

func TestPlanSecurityAllPorts(t *testing.T) {
	plan := PlanSecurity([]Firewall{normalized(t, "any-tcp", func(f *Firewall) {
		f.Allowed = []ProtocolPorts{{Protocol: "tcp"}, {Protocol: "icmp"}}
	})})
	want := []SecurityRule{
		{Ingress: true, Rank: 2, Allow: true, Protocol: "icmp", RemoteRange: "0.0.0.0/0"},
		{Ingress: true, Rank: 2, Allow: true, Protocol: "tcp", PortMin: 1, PortMax: 65535, RemoteRange: "0.0.0.0/0"},
		impliedEgress,
	}
	if !reflect.DeepEqual(plan.Base, want) {
		t.Errorf("got %+v", plan.Base)
	}
}
