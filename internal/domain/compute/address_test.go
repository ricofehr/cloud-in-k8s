package compute

import (
	"errors"
	"strings"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

func TestAddressStatus(t *testing.T) {
	cases := map[string]struct {
		address Address
		want    string
	}{
		"no IP yet":   {Address{}, AddressReserving},
		"held":        {Address{IP: "203.0.113.10"}, AddressReserved},
		"in use":      {Address{IP: "203.0.113.10", Users: []string{"r1-a.vm-1"}}, AddressInUse},
		"user, no IP": {Address{Users: []string{"r1-a.vm-1"}}, AddressReserving},
	}
	for name, tc := range cases {
		if got := tc.address.Status(); got != tc.want {
			t.Errorf("%s: got %s, want %s", name, got, tc.want)
		}
	}
}

func TestPrepareAddress(t *testing.T) {
	address := Address{Meta: Meta{Name: "web"}, Region: "r1"}
	if err := PrepareAddress(&address); err != nil || address.NetworkTier != NetworkTierPremium {
		t.Errorf("defaults: %+v, %v", address, err)
	}
	cases := map[string]func(*Address){
		"bad name":     func(a *Address) { a.Name = "Web" },
		"long text":    func(a *Address) { a.Description = strings.Repeat("x", maxDescriptionLength+1) },
		"bad label":    func(a *Address) { a.Labels = map[string]string{"A": "b"} },
		"unknown tier": func(a *Address) { a.NetworkTier = "FIXED_STANDARD" },
	}
	for name, mutate := range cases {
		candidate := Address{Meta: Meta{Name: "web"}, Region: "r1"}
		mutate(&candidate)
		if err := PrepareAddress(&candidate); !apierror.Is(err, apierror.InvalidArgument) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestAddressQuotaAndDeletion(t *testing.T) {
	quotas := Quotas{StaticAddresses: 2}
	if err := CheckStaticAddressQuota(quotas, []Address{{}}); err != nil {
		t.Errorf("below the quota: %v", err)
	}
	if err := CheckStaticAddressQuota(quotas, []Address{{}, {}}); !apierror.Is(err, apierror.ResourceExhausted) {
		t.Errorf("at the quota: %v", err)
	}
	if err := CheckDeleteAddress(Address{Meta: Meta{Name: "web"}, IP: "203.0.113.10"}); err != nil {
		t.Errorf("reserved address: %v", err)
	}
	err := CheckDeleteAddress(Address{Meta: Meta{Name: "web"}, IP: "203.0.113.10", Users: []string{"r1-a.vm-1"}})
	var refusal *apierror.Error
	if !errors.As(err, &refusal) || refusal.Reason != ReasonInUse || !strings.Contains(err.Error(), `"vm-1"`) {
		t.Errorf("address in use: %v", err)
	}
	addresses := []Address{{Meta: Meta{Name: "a"}, Region: "r1", IP: "203.0.113.10"}, {Meta: Meta{Name: "b"}, Region: "r2", IP: "203.0.113.11"}}
	if found, ok := AddressWithIP(addresses, "r2", "203.0.113.11"); !ok || found.Name != "b" {
		t.Errorf("lookup by IP: %+v, %v", found, ok)
	}
	if _, ok := AddressWithIP(addresses, "r1", "203.0.113.11"); ok {
		t.Error("an address of another region was found")
	}
}

func TestAccessConfigurations(t *testing.T) {
	instance := validInstance()
	if err := instance.AddAccessConfig(AccessConfig{NatIP: "203.0.113.010"}); !apierror.Is(err, apierror.InvalidArgument) {
		t.Errorf("malformed natIP: %v", err)
	}
	if err := instance.AddAccessConfig(AccessConfig{NatIP: "2001:db8::1"}); !apierror.Is(err, apierror.InvalidArgument) {
		t.Errorf("IPv6 natIP: %v", err)
	}
	if err := instance.AddAccessConfig(AccessConfig{NatIP: "203.0.113.10"}); err != nil {
		t.Fatal(err)
	}
	if config := instance.Interface.AccessConfigs[0]; config.Name != DefaultAccessConfigName || config.Ephemeral() || config.NetworkTier != NetworkTierPremium {
		t.Errorf("added configuration: %+v", config)
	}
	if err := instance.AddAccessConfig(AccessConfig{}); !apierror.Is(err, apierror.InvalidArgument) {
		t.Errorf("second configuration: %v", err)
	}
	if user, used := ExternalAddressUser([]Instance{instance}, "203.0.113.10"); !used || user.Name != instance.Name {
		t.Errorf("user of the address: %+v, %v", user, used)
	}
	if err := instance.DeleteAccessConfig("other"); !apierror.Is(err, apierror.InvalidArgument) {
		t.Errorf("unknown configuration: %v", err)
	}
	if err := instance.DeleteAccessConfig(DefaultAccessConfigName); err != nil || len(instance.Interface.AccessConfigs) != 0 {
		t.Errorf("delete: %v, %+v", err, instance.Interface.AccessConfigs)
	}
}

func TestExternalAddressesInUse(t *testing.T) {
	with := func(running bool, config ...AccessConfig) Instance {
		instance := validInstance()
		instance.Running, instance.Interface.AccessConfigs = running, config
		return instance
	}
	cases := map[string]struct {
		instance Instance
		holds    bool
	}{
		"no configuration":        {with(true), false},
		"ephemeral, running":      {with(true, AccessConfig{}), true},
		"ephemeral, stopped":      {with(false, AccessConfig{}), false},
		"static, stopped":         {with(false, AccessConfig{NatIP: "203.0.113.10"}), true},
		"static, running":         {with(true, AccessConfig{NatIP: "203.0.113.10"}), true},
		"no configuration, false": {with(false), false},
	}
	for name, tc := range cases {
		if got := tc.instance.HoldsExternalAddress(); got != tc.holds {
			t.Errorf("%s: got %v", name, got)
		}
	}
	quotas := Quotas{InUseAddresses: 2}
	held := []Instance{with(true, AccessConfig{}), with(false, AccessConfig{}), with(false, AccessConfig{NatIP: "203.0.113.10"})}
	if err := CheckInUseAddressQuota(quotas, held, 0); !apierror.Is(err, apierror.ResourceExhausted) {
		t.Errorf("at the quota: %v", err)
	}
	if err := CheckInUseAddressQuota(quotas, held[:2], 0); err != nil {
		t.Errorf("below the quota, stopped ephemeral not counted: %v", err)
	}
	if err := CheckInUseAddressQuota(quotas, held[:2], 1); !apierror.Is(err, apierror.ResourceExhausted) {
		t.Errorf("an address of another holder counts: %v", err)
	}
}
