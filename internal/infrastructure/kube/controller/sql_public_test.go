package controller_test

import (
	"net/netip"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubeovn"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/controller"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
)

// publicInstance makes an instance with a public address, authorized for the given sources, and
// with a private network when it is given one.
func (b backend) publicInstance(name, id, network string, authorized ...string) *v1alpha1.SQLInstance {
	b.t.Helper()
	return b.sqlInstance(name, id, func(spec *v1alpha1.SQLInstanceSpec) {
		config := v1alpha1.SQLIPConfiguration{IPv4Enabled: true}
		if network != "" {
			config.PrivateNetwork = "projects/" + netProject + "/global/networks/" + network
			config.AllocatedIPRange = "sql-range"
		}
		for _, source := range authorized {
			config.AuthorizedNetworks = append(config.AuthorizedNetworks, v1alpha1.SQLAuthorizedNetwork{Value: source})
		}
		spec.Settings.IPConfiguration = config
	})
}

// reservationOf returns the reservation of the public address an instance holds.
func (b backend) reservationOf(instance *v1alpha1.SQLInstance) (*kubeovn.Vip, bool) {
	b.t.Helper()
	b.get(instance)
	reservation := &kubeovn.Vip{ObjectMeta: metav1.ObjectMeta{Name: backendName(instance)}}
	return reservation, b.get(reservation)
}

// publicAddressOf returns the PRIMARY address an instance reports, empty when it has none.
func publicAddressOf(instance *v1alpha1.SQLInstance) string {
	for _, address := range instance.Status.IPAddresses {
		if address.Type == sql.AddressPrimary {
			return address.IPAddress
		}
	}
	return ""
}

func initContainerOf(t *testing.T, pod corev1.PodSpec) corev1.Container {
	t.Helper()
	if len(pod.InitContainers) != 1 {
		t.Fatalf("init containers = %d, want the one that sets up the public address", len(pod.InitContainers))
	}
	return pod.InitContainers[0]
}

func TestSQLPublicOnlyInstance(t *testing.T) {
	t.Parallel()
	b := startSQLPrivate(t)
	instance := b.publicInstance("public", "50", "", "198.51.100.0/24", "203.0.113.77")
	b.ready(instance)

	reservation, held := b.reservationOf(instance)
	if !held {
		t.Fatal("the instance holds no reservation of the external network")
	}
	if reservation.Spec.Subnet != kubetest.ExternalSubnet || reservation.Labels[ownerUID] != string(instance.UID) {
		t.Errorf("reservation = %+v, labels = %v", reservation.Spec, reservation.Labels)
	}
	address := reservation.Status.V4IP
	if !netip.MustParsePrefix("203.0.113.0/24").Contains(netip.MustParseAddr(address)) {
		t.Fatalf("the reservation holds %q, outside the external network", address)
	}
	wantAddresses := []v1alpha1.SQLIPAddress{{Type: sql.AddressPrimary, IPAddress: address}}
	if !slices.Equal(instance.Status.IPAddresses, wantAddresses) {
		t.Errorf("ipAddresses = %+v, want %+v", instance.Status.IPAddresses, wantAddresses)
	}
	if instance.Status.ProducerSubnetwork != "" {
		t.Errorf("an instance with no private network has a block: %q", instance.Status.ProducerSubnetwork)
	}

	proxy := b.proxyOf(instance)
	pod := proxy.Spec.Template
	if got := pod.Annotations["k8s.v1.cni.cncf.io/networks"]; got != "kube-system/external@ext0" {
		t.Errorf("attachments = %q, want the external network under the name the init container looks for", got)
	}
	main := pod.Spec.Containers[0]
	wantArgs := []string{
		"sql-proxy", "--listen=" + address + ":5432@ext0=198.51.100.0/24,203.0.113.77",
		"--target=db-50-rw." + netNamespace + ".svc:5432", "--health=$(POD_IP):8081",
	}
	if !slices.Equal(main.Args, wantArgs) {
		t.Errorf("proxy args = %q, want %q", main.Args, wantArgs)
	}
	checkRestricted(t, pod.Spec)

	// The init container gives the pod the address, and is the only one that holds capabilities.
	init := initContainerOf(t, pod.Spec)
	wantInitArgs := []string{"sql-proxy-routes", "--interface=ext0", "--address=" + address + "/24", "--gateway=203.0.113.1"}
	if init.Image != kubetest.PlatformImage || !slices.Equal(init.Args, wantInitArgs) {
		t.Errorf("init image = %q, args = %q, want %q", init.Image, init.Args, wantInitArgs)
	}
	security := init.SecurityContext
	switch {
	case security == nil || security.Capabilities == nil:
		t.Fatalf("init security context = %+v", security)
	case !slices.Equal(security.Capabilities.Drop, []corev1.Capability{"ALL"}) ||
		!slices.Equal(security.Capabilities.Add, []corev1.Capability{"NET_ADMIN", "NET_RAW"}):
		t.Errorf("init capabilities = %+v, want ALL dropped and NET_ADMIN, NET_RAW added", security.Capabilities)
	case security.AllowPrivilegeEscalation == nil || *security.AllowPrivilegeEscalation, security.Privileged != nil && *security.Privileged:
		t.Errorf("init security context = %+v", security)
	case security.ReadOnlyRootFilesystem == nil || !*security.ReadOnlyRootFilesystem:
		t.Errorf("init root filesystem is writable: %+v", security)
	}
	if main.SecurityContext.Capabilities.Add != nil {
		t.Errorf("the proxy holds capabilities: %+v", main.SecurityContext.Capabilities)
	}
}

func TestSQLPublicAndPrivateInstance(t *testing.T) {
	t.Parallel()
	b := startSQLPrivate(t)
	instance := b.publicInstance("both", "51", "net-a", "198.51.100.7")
	b.ready(instance)

	reservation, _ := b.reservationOf(instance)
	want := []v1alpha1.SQLIPAddress{
		{Type: sql.AddressPrimary, IPAddress: reservation.Status.V4IP},
		{Type: sql.AddressPrivate, IPAddress: "10.60.0.2"},
	}
	if !slices.Equal(instance.Status.IPAddresses, want) {
		t.Errorf("ipAddresses = %+v, want %+v", instance.Status.IPAddresses, want)
	}
	proxy := b.proxyOf(instance)
	block := &v1alpha1.ProducerSubnetwork{ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: "sql-db-51"}}
	b.get(block)
	wantNetworks := netNamespace + "/" + block.Status.Attachment + "@priv0,kube-system/external@ext0"
	annotations := proxy.Spec.Template.Annotations
	if annotations["k8s.v1.cni.cncf.io/networks"] != wantNetworks {
		t.Errorf("attachments = %q, want %q", annotations["k8s.v1.cni.cncf.io/networks"], wantNetworks)
	}
	if annotations[block.Status.Attachment+"."+netNamespace+".ovn.kubernetes.io/ip_address"] != "10.60.0.2" {
		t.Errorf("the private address is not asked for: %v", annotations)
	}
	wantListeners := []string{"--listen=" + reservation.Status.V4IP + ":5432@ext0=198.51.100.7", "--listen=10.60.0.2:5432@priv0"}
	if got := proxy.Spec.Template.Spec.Containers[0].Args[1:3]; !slices.Equal(got, wantListeners) {
		t.Errorf("listeners = %q, want %q", got, wantListeners)
	}
}

func TestSQLPublicAddressWithoutAuthorizedNetworkIsClosed(t *testing.T) {
	t.Parallel()
	b := startSQLPrivate(t)
	instance := b.publicInstance("closed", "52", "")
	b.ready(instance)
	reservation, _ := b.reservationOf(instance)
	// "address=" with no source after it is a listener that refuses every source.
	want := "--listen=" + reservation.Status.V4IP + ":5432@ext0="
	if got := b.proxyOf(instance).Spec.Template.Spec.Containers[0].Args[1]; got != want {
		t.Errorf("listener = %q, want %q", got, want)
	}
}

func TestSQLAuthorizedNetworksChangeTheListenerNotTheAddress(t *testing.T) {
	t.Parallel()
	b := startSQLPrivate(t)
	instance := b.publicInstance("moving", "53", "", "198.51.100.7")
	b.ready(instance)
	reservation, _ := b.reservationOf(instance)
	address := reservation.Status.V4IP

	b.changeSQL(instance, func(spec *v1alpha1.SQLInstanceSpec) {
		spec.Settings.IPConfiguration.AuthorizedNetworks = []v1alpha1.SQLAuthorizedNetwork{{Value: "192.0.2.0/24"}}
	})
	want := "--listen=" + address + ":5432@ext0=192.0.2.0/24"
	eventually(t, "the proxy to listen for the new sources", func() bool {
		return b.get(b.proxyOf(instance)) && b.proxyOf(instance).Spec.Template.Spec.Containers[0].Args[1] == want
	})
	b.ready(instance)
	if kept, _ := b.reservationOf(instance); kept.Status.V4IP != address || publicAddressOf(instance) != address {
		t.Errorf("the address moved from %s to %s (reports %s)", address, kept.Status.V4IP, publicAddressOf(instance))
	}
}

func TestSQLPublicAddressIsReleasedWhenIPv4IsTurnedOff(t *testing.T) {
	t.Parallel()
	b := startSQLPrivate(t)
	instance := b.publicInstance("leaving", "54", "net-a", "198.51.100.7")
	b.ready(instance)
	reservation, held := b.reservationOf(instance)
	if !held {
		t.Fatal("the instance holds no public address")
	}

	b.changeSQL(instance, func(spec *v1alpha1.SQLInstanceSpec) { spec.Settings.IPConfiguration.IPv4Enabled = false })
	b.ready(instance)
	eventually(t, "the public address to be given back", func() bool { return b.gone(reservation) })
	if b.get(instance); publicAddressOf(instance) != "" || len(instance.Status.IPAddresses) != 1 || instance.Status.IPAddresses[0].Type != sql.AddressPrivate {
		t.Errorf("ipAddresses = %+v, want the private one only", instance.Status.IPAddresses)
	}
	pod := b.proxyOf(instance).Spec.Template
	if len(pod.Spec.InitContainers) != 0 || strings.Contains(pod.Annotations["k8s.v1.cni.cncf.io/networks"], "external") {
		t.Errorf("the proxy still sets up the public address: init = %d, attachments = %q", len(pod.Spec.InitContainers), pod.Annotations["k8s.v1.cni.cncf.io/networks"])
	}
	if got := pod.Spec.Containers[0].Args[1]; got != "--listen=10.60.0.2:5432@priv0" {
		t.Errorf("listener = %q", got)
	}

	// Turned on again, it takes an address from the network once more.
	b.changeSQL(instance, func(spec *v1alpha1.SQLInstanceSpec) { spec.Settings.IPConfiguration.IPv4Enabled = true })
	b.ready(instance)
	if _, held := b.reservationOf(instance); !held || publicAddressOf(instance) == "" {
		t.Errorf("no public address after it was turned on again: %+v", instance.Status.IPAddresses)
	}
}

func TestSQLPublicInstanceDeletionGivesTheAddressBack(t *testing.T) {
	t.Parallel()
	b := startSQLPrivate(t)
	instance := b.publicInstance("gone", "55", "", "198.51.100.7")
	b.ready(instance)
	reservation, _ := b.reservationOf(instance)
	proxy := b.proxyOf(instance)

	b.delete(instance)
	eventually(t, "the instance, its proxy and its public address to be gone", func() bool {
		return b.gone(instance) && b.gone(proxy) && b.gone(reservation)
	})
}

func TestSQLPublicAddressPastTheInUseQuota(t *testing.T) {
	t.Parallel()
	topology := kubetest.Topology(true)
	topology.Quotas.InUseAddresses = 1
	b := startSQLNetwork(t, topology)
	first := b.publicInstance("first", "56", "", "198.51.100.7")
	b.ready(first)

	second := b.publicInstance("second", "57", "", "198.51.100.7")
	message := b.failed(second, v1alpha1.ReasonBackendFailed)
	if !strings.Contains(message, "quota exceeded") || !strings.Contains(message, "external addresses in use") {
		t.Errorf("message = %q", message)
	}
	if _, held := b.reservationOf(second); held {
		t.Error("an instance past the quota holds a reservation")
	}
	if b.get(second); publicAddressOf(second) != "" || second.Status.State == sql.StateRunnable {
		t.Errorf("status = %+v", second.Status)
	}
}

func TestSQLPublicAddressWithoutAnExternalNetwork(t *testing.T) {
	t.Parallel()
	topology := kubetest.Topology(true)
	topology.ExternalSubnet = ""
	b := startSQLNetwork(t, topology)
	instance := b.publicInstance("nowhere", "58", "", "198.51.100.7")
	if message := b.failed(instance, v1alpha1.ReasonBackendFailed); !strings.Contains(message, "no external network") {
		t.Errorf("message = %q", message)
	}
}

func TestAttachmentOfASubnetProvider(t *testing.T) {
	t.Parallel()
	for provider, want := range map[string]string{
		"ovn-vpc-external-network.kube-system":     "kube-system/ovn-vpc-external-network",
		"ovn-vpc-external-network.kube-system.ovn": "kube-system/ovn-vpc-external-network",
		"ovn":          "",
		"":             "",
		"a.b.c.d":      "",
		".kube-system": "",
	} {
		got, err := controller.AttachmentOf(provider)
		if (err != nil) != (want == "") || got != want {
			t.Errorf("AttachmentOf(%q) = %q, %v; want %q", provider, got, err, want)
		}
	}
}
