package controller_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cnpg"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubeovn"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/nad"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
)

const (
	privateNetwork = "projects/" + netProject + "/global/networks/net-a"
	proxyLabel     = "cloudk8s.dev/sql-proxy"
)

// startSQLPrivate starts a test API server with both the network backend and CloudNativePG
// simulated, and a network with a subnetwork, a reserved range and a private services
// connection in the project namespace.
func startSQLPrivate(t *testing.T) backend {
	t.Helper()
	return startSQLNetwork(t, kubetest.Topology(true))
}

// startSQLNetwork is startSQLPrivate for an installation with the topology it is given.
func startSQLNetwork(t *testing.T, topology compute.Topology) backend {
	t.Helper()
	env := kubetest.Start(t, kubetest.WithNetworkBackend(), kubetest.WithSQLBackend())
	env.StartSimulator(t)
	env.StartCNPGSimulator(t)
	env.StartControllersFor(t, topology, kubetest.SQLConfig())
	if err := env.Client.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: netNamespace}}); err != nil {
		t.Fatal(err)
	}
	b := backend{t: t, env: env}
	b.network("net-a", false)
	b.ready(b.subnetwork("sub-a", "net-a", "10.10.0.0/24"))
	b.reservedRange("sql-range", "net-a", 16, "10.60.0.0")
	b.connection("net-a", "sql-range")
	b.network("net-lonely", false)
	return b
}

func (b backend) privateInstance(name, id, network string) *v1alpha1.SQLInstance {
	b.t.Helper()
	return b.sqlInstance(name, id, func(spec *v1alpha1.SQLInstanceSpec) {
		spec.Settings.IPConfiguration = v1alpha1.SQLIPConfiguration{
			PrivateNetwork: "projects/" + netProject + "/global/networks/" + network, AllocatedIPRange: "sql-range",
		}
	})
}

func (b backend) proxyOf(instance *v1alpha1.SQLInstance) *appsv1.Deployment {
	b.t.Helper()
	proxy := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: "sql-" + instance.Spec.BackendName + "-proxy"}}
	if !b.get(proxy) {
		b.t.Fatalf("the proxy %s does not exist", proxy.Name)
	}
	return proxy
}

func (b backend) routesOf(proxy *appsv1.Deployment, provider string) []kubeovn.Route {
	b.t.Helper()
	var routes []kubeovn.Route
	if err := json.Unmarshal([]byte(proxy.Spec.Template.Annotations[provider+".kubernetes.io/routes"]), &routes); err != nil {
		b.t.Fatalf("routes annotation %q: %v", proxy.Spec.Template.Annotations, err)
	}
	return routes
}

func TestSQLPrivateInstance(t *testing.T) {
	t.Parallel()
	b := startSQLPrivate(t)
	instance := b.privateInstance("private", "40", "net-a")
	b.ready(instance)

	// The private block: a /28 of the connection, in the range the instance names.
	block := &v1alpha1.ProducerSubnetwork{ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: "sql-db-40"}}
	if !b.get(block) {
		t.Fatal("the private block does not exist")
	}
	wantSpec := v1alpha1.ProducerSubnetworkSpec{Connection: "net-a", Region: kubetest.Region, PrefixLength: 28, Range: "sql-range"}
	if block.Spec != wantSpec {
		t.Errorf("block spec = %+v, want %+v", block.Spec, wantSpec)
	}
	if len(block.OwnerReferences) != 1 || block.OwnerReferences[0].UID != instance.UID || block.Labels[ownerUID] != string(instance.UID) ||
		block.Labels[v1alpha1.ProjectIDLabel] != netProject {
		t.Errorf("block owner = %+v, labels = %v", block.OwnerReferences, block.Labels)
	}
	if block.Status.CIDR != "10.60.0.0/28" || block.Status.Gateway != "10.60.0.1" {
		t.Fatalf("block status = %+v", block.Status)
	}
	b.get(instance)
	if instance.Status.ProducerSubnetwork != block.Name {
		t.Errorf("status.producerSubnetwork = %q, want %q", instance.Status.ProducerSubnetwork, block.Name)
	}
	wantAddresses := []v1alpha1.SQLIPAddress{{Type: sql.AddressPrivate, IPAddress: "10.60.0.2"}}
	if !slices.Equal(instance.Status.IPAddresses, wantAddresses) {
		t.Errorf("ipAddresses = %+v, want %+v", instance.Status.IPAddresses, wantAddresses)
	}

	// The proxy that holds that address.
	proxy := b.proxyOf(instance)
	spec, pod := proxy.Spec, proxy.Spec.Template
	if *spec.Replicas != 1 || spec.Strategy.Type != appsv1.RecreateDeploymentStrategyType || spec.Strategy.RollingUpdate != nil {
		t.Errorf("replicas = %d, strategy = %+v", *spec.Replicas, spec.Strategy)
	}
	if spec.Selector.MatchLabels[proxyLabel] != "db-40" || pod.Labels[proxyLabel] != "db-40" || pod.Labels[v1alpha1.ProjectIDLabel] != netProject {
		t.Errorf("selector = %v, pod labels = %v", spec.Selector.MatchLabels, pod.Labels)
	}
	if proxy.Labels[ownerUID] != string(instance.UID) || len(proxy.OwnerReferences) != 1 || proxy.OwnerReferences[0].UID != instance.UID {
		t.Errorf("proxy labels = %v, owner = %+v", proxy.Labels, proxy.OwnerReferences)
	}
	provider := block.Status.Attachment + "." + netNamespace + ".ovn"
	annotations := pod.Annotations
	if annotations["k8s.v1.cni.cncf.io/networks"] != netNamespace+"/"+block.Status.Attachment+"@priv0" ||
		annotations[provider+".kubernetes.io/ip_address"] != "10.60.0.2" {
		t.Errorf("attachment annotations = %v", annotations)
	}
	if want := []kubeovn.Route{{Destination: "10.10.0.0/24", Gateway: "10.60.0.1"}}; !slices.Equal(b.routesOf(proxy, provider), want) {
		t.Errorf("routes = %+v, want %+v", b.routesOf(proxy, provider), want)
	}
	if len(pod.Spec.Containers) != 1 {
		t.Fatalf("containers = %d", len(pod.Spec.Containers))
	}
	container := pod.Spec.Containers[0]
	wantArgs := []string{"sql-proxy", "--listen=10.60.0.2:5432@priv0", "--target=db-40-rw." + netNamespace + ".svc:5432", "--health=$(POD_IP):8081"}
	if container.Image != kubetest.PlatformImage || !slices.Equal(container.Args, wantArgs) {
		t.Errorf("image = %q, args = %q, want %q", container.Image, container.Args, wantArgs)
	}
	if container.ReadinessProbe == nil || container.ReadinessProbe.HTTPGet == nil || container.ReadinessProbe.HTTPGet.Path != "/readyz" {
		t.Errorf("readiness probe = %+v", container.ReadinessProbe)
	}
	checkRestricted(t, pod.Spec)

	// The policy of the servers admits exactly the pods carrying the label the proxy carries.
	policy := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: "sql-db-40"}}
	if !b.get(policy) || policy.Spec.Ingress[1].From[0].PodSelector.MatchLabels[proxyLabel] != "db-40" {
		t.Errorf("policy = %+v", policy.Spec.Ingress)
	}
}

// checkRestricted fails unless a pod runs under the restricted Pod Security profile, as non-root.
func checkRestricted(t *testing.T, pod corev1.PodSpec) {
	t.Helper()
	container := pod.Containers[0]
	security, podSecurity := container.SecurityContext, pod.SecurityContext
	switch {
	case podSecurity == nil || podSecurity.RunAsNonRoot == nil || !*podSecurity.RunAsNonRoot || podSecurity.RunAsUser == nil || *podSecurity.RunAsUser == 0:
		t.Errorf("pod security context = %+v, want non-root", podSecurity)
	case podSecurity.SeccompProfile == nil || podSecurity.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault:
		t.Errorf("seccomp profile = %+v", podSecurity.SeccompProfile)
	case security == nil || security.AllowPrivilegeEscalation == nil || *security.AllowPrivilegeEscalation:
		t.Errorf("container security context = %+v", security)
	case security.Capabilities == nil || !slices.Equal(security.Capabilities.Drop, []corev1.Capability{"ALL"}) || len(security.Capabilities.Add) != 0:
		t.Errorf("capabilities = %+v", security.Capabilities)
	case security.ReadOnlyRootFilesystem == nil || !*security.ReadOnlyRootFilesystem, security.Privileged != nil && *security.Privileged:
		t.Errorf("container security context = %+v", security)
	case pod.AutomountServiceAccountToken == nil || *pod.AutomountServiceAccountToken || pod.HostNetwork:
		t.Error("the proxy needs no service account token and no host network")
	}
}

func TestSQLProxyRollsWithTheSubnetworksOfTheNetwork(t *testing.T) {
	t.Parallel()
	b := startSQLPrivate(t)
	instance := b.privateInstance("rolling", "41", "net-a")
	b.ready(instance)
	proxy := b.proxyOf(instance)
	block := &v1alpha1.ProducerSubnetwork{ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: "sql-db-41"}}
	b.get(block)
	provider := block.Status.Attachment + "." + netNamespace + ".ovn"
	generation := proxy.Generation

	added := b.subnetwork("sub-b", "net-a", "10.10.1.0/24")
	b.ready(added)
	want := []kubeovn.Route{{Destination: "10.10.0.0/24", Gateway: "10.60.0.1"}, {Destination: "10.10.1.0/24", Gateway: "10.60.0.1"}}
	eventually(t, "the proxy to route to the new subnetwork", func() bool {
		return b.get(proxy) && slices.Equal(b.routesOf(proxy, provider), want)
	})
	if proxy.Generation <= generation {
		t.Errorf("the template changed but the generation did not: %d", proxy.Generation)
	}

	b.delete(added)
	eventually(t, "the proxy to drop the route of the deleted subnetwork", func() bool {
		return b.get(proxy) && len(b.routesOf(proxy, provider)) == 1
	})
	b.ready(instance)

	// A pass over an instance in force changes nothing.
	stable := proxy.Generation
	b.changeSQL(instance, func(spec *v1alpha1.SQLInstanceSpec) { spec.RestartSequence = 1 })
	b.ready(instance)
	if b.get(proxy); proxy.Generation != stable {
		t.Errorf("the proxy was rewritten by a pass that changed nothing: generation %d, was %d", proxy.Generation, stable)
	}
}

func TestSQLInstanceWaitsForItsProxy(t *testing.T) {
	t.Parallel()
	b := startSQLPrivate(t)
	b.env.PauseProxies(true)
	instance := b.privateInstance("proxied", "42", "net-a")
	eventually(t, "the instance to wait for its proxy while its servers are healthy", func() bool {
		condition := b.condition(instance)
		return condition != nil && condition.Status == metav1.ConditionFalse && strings.Contains(condition.Message, "front proxy") &&
			b.cluster(instance).Status.Phase == cnpg.PhaseHealthy
	})
	if b.get(instance); instance.Status.State == sql.StateRunnable {
		t.Error("an instance whose proxy is not available is RUNNABLE")
	}

	b.env.PauseProxies(false)
	b.ready(instance)
	if b.get(instance); instance.Status.State != sql.StateRunnable {
		t.Errorf("state = %q", instance.Status.State)
	}
}

func TestSQLStoppedInstanceDoesNotWaitForItsProxy(t *testing.T) {
	t.Parallel()
	b := startSQLPrivate(t)
	instance := b.privateInstance("sleeping", "43", "net-a")
	b.ready(instance)

	b.changeSQL(instance, func(spec *v1alpha1.SQLInstanceSpec) { spec.Settings.ActivationPolicy = string(sql.Never) })
	eventually(t, "the proxy to become unavailable with its servers stopped", func() bool {
		return b.get(b.proxyOf(instance)) && b.proxyOf(instance).Status.AvailableReplicas == 0
	})
	b.ready(instance)
	if b.get(instance); instance.Status.State != sql.StateRunnable || len(instance.Status.IPAddresses) != 1 {
		t.Errorf("a stopped instance keeps its address: state = %q, addresses = %+v", instance.Status.State, instance.Status.IPAddresses)
	}
}

func TestSQLPrivateNetworkWithoutAConnection(t *testing.T) {
	t.Parallel()
	b := startSQLPrivate(t)
	instance := b.privateInstance("unconnected", "44", "net-lonely")
	message := b.failed(instance, v1alpha1.ReasonBackendFailed)
	if !strings.Contains(message, "needs a private services connection") || !strings.Contains(message, "net-lonely") {
		t.Errorf("message = %q", message)
	}
	// Nothing runs for an instance that cannot be served: neither a block, nor a proxy, nor servers.
	for name, object := range map[string]client.Object{
		"block":   &v1alpha1.ProducerSubnetwork{ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: "sql-db-44"}},
		"proxy":   &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: "sql-db-44-proxy"}},
		"cluster": &cnpg.Cluster{ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: "db-44"}},
	} {
		if !b.gone(object) {
			t.Errorf("an instance that failed its precondition has a %s", name)
		}
	}
	if b.get(instance); instance.Status.State == sql.StateRunnable || instance.Status.ProducerSubnetwork != "" {
		t.Errorf("status = %+v", instance.Status)
	}
}

func TestSQLPrivateBlockThatFindsNoRange(t *testing.T) {
	t.Parallel()
	b := startSQLPrivate(t)
	instance := b.sqlInstance("norange", "45", func(spec *v1alpha1.SQLInstanceSpec) {
		spec.Settings.IPConfiguration = v1alpha1.SQLIPConfiguration{PrivateNetwork: privateNetwork, AllocatedIPRange: "elsewhere"}
	})
	message := b.failed(instance, v1alpha1.ReasonBackendFailed)
	if !strings.Contains(message, "private block") || !strings.Contains(message, "elsewhere") {
		t.Errorf("message = %q", message)
	}
	if !b.gone(&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: "sql-db-45-proxy"}}) {
		t.Error("a proxy runs for an instance that holds no block")
	}
}

func TestSQLInstanceNeverAdoptsABlock(t *testing.T) {
	t.Parallel()
	b := startSQLPrivate(t)
	stranger := &v1alpha1.ProducerSubnetwork{
		ObjectMeta: metav1.ObjectMeta{Name: "sql-db-46"},
		Spec:       v1alpha1.ProducerSubnetworkSpec{Connection: "net-a", Region: kubetest.Region, PrefixLength: 28},
	}
	b.create(stranger)
	b.ready(stranger)
	instance := b.privateInstance("taken", "46", "net-a")
	if message := b.failed(instance, v1alpha1.ReasonBackendConflict); !strings.Contains(message, "sql-db-46") {
		t.Errorf("message = %q", message)
	}
}

func TestSQLPrivateInstanceDeletion(t *testing.T) {
	t.Parallel()
	b := startSQLPrivate(t)
	instance := b.privateInstance("leaving", "47", "net-a")
	b.ready(instance)
	proxy := b.proxyOf(instance)
	block := &v1alpha1.ProducerSubnetwork{ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: "sql-db-47"}}
	b.get(block)
	subnet := &kubeovn.Subnet{ObjectMeta: metav1.ObjectMeta{Name: block.Status.Attachment}}
	attachment := &nad.NetworkAttachmentDefinition{ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: block.Status.Attachment}}
	if !b.get(subnet) || !b.get(attachment) {
		t.Fatal("the subnet and the attachment of the block do not exist")
	}

	b.delete(instance)
	eventually(t, "the instance, its proxy, its block and its servers to be gone", func() bool {
		return b.gone(instance) && b.gone(proxy) && b.gone(block) && b.gone(subnet) && b.gone(attachment) &&
			b.gone(&cnpg.Cluster{ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: "db-47"}})
	})

	// The block it held is free for the next instance.
	next := b.privateInstance("next", "48", "net-a")
	b.ready(next)
	if b.get(next); next.Status.IPAddresses[0].IPAddress != "10.60.0.2" {
		t.Errorf("the next instance got %+v", next.Status.IPAddresses)
	}
}
