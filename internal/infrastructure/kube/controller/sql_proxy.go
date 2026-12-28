package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cnpg"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubeovn"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
)

const (
	// privateBlockPrefix is the size of the block an instance takes from its connection's ranges:
	// a /28 holds the gateway, the proxy and the addresses the platform keeps in every subnet.
	privateBlockPrefix = 28

	proxyHealthPort    = 8081
	proxyHealthPath    = "/readyz"
	proxyGraceSeconds  = 30
	proxyContainerName = "proxy"
	// podIPEnv names the variable that holds the address of the pod on the cluster network.
	podIPEnv = "POD_IP"
	// publicAddressContainerName names the init container that sets up the public address.
	publicAddressContainerName = "public-address"
	proxyRunAs                 = 65532
	proxyReplicas              = 1
	// proxyComponent names the proxies among the workloads of a project namespace.
	proxyComponent = "cloud-sql-proxy"
	// privateInterface is the name the proxy's interface on the producer network is given.
	privateInterface = "priv0"
)

// proxyName names the Deployment of the front proxy of an instance.
func proxyName(cluster string) string { return "sql-" + cluster + "-proxy" }

// blockName names the ProducerSubnetwork an instance takes its private address from.
func blockName(cluster string) string { return "sql-" + cluster }

// privateSide is what an instance with a private network needs from the network backend, as far
// as it is in place.
type privateSide struct {
	// block is the private block of the instance, once it holds one.
	block *v1alpha1.ProducerSubnetwork
	// address is the private address of the instance: the first one after the gateway of the block.
	address netip.Addr
	// routes are the routes of the proxy to the subnetworks of the private network.
	routes []kubeovn.Route
}

// frontEnd is the addresses a proxy holds: one of its sides, or both. A side an instance has no
// use for is nil.
type frontEnd struct {
	private *privateSide
	public  *publicSide
}

// privateNetworkOf returns the network an instance takes its private address in, empty when it
// has none.
func privateNetworkOf(instance *v1alpha1.SQLInstance) (string, error) {
	project, _ := v1alpha1.ProjectOfNamespace(instance.Namespace)
	return store.SQLInstanceFromObject(instance).Settings.IPConfiguration.Network(project)
}

// ensureFrontEnd gives an instance the addresses it is due and the proxy that holds them in front
// of its servers, and reports them in its status. It says what is still to be waited for. An
// instance with a private network gets a block of it, one with a public address a reservation
// on the external network. The public address of an instance that no longer wants one is
// released once the proxy is rid of it.
func (r *SQLInstanceReconciler) ensureFrontEnd(ctx context.Context, instance *v1alpha1.SQLInstance, hibernating bool) (waitingFor string, err error) {
	private, waitingFor, err := r.ensurePrivateSide(ctx, instance)
	if err != nil || waitingFor != "" {
		return waitingFor, err
	}
	public, waitingFor, err := r.publicSideOf(ctx, instance)
	if err != nil || waitingFor != "" {
		return waitingFor, err
	}
	front := frontEnd{private: private, public: public}
	instance.Status.IPAddresses = front.addresses()
	if private == nil && public == nil {
		return "", nil
	}
	proxy, err := r.ensureProxy(ctx, instance, front)
	if err != nil {
		return "", err
	}
	if public == nil && r.Topology.NetworkBackend {
		if waitingFor, err := r.releasePublicAddress(ctx, instance, proxy); err != nil || waitingFor != "" {
			return waitingFor, err
		}
	}
	if hibernating || proxyAvailable(proxy) {
		return "", nil
	}
	return "the front proxy of the instance", nil
}

// addresses are the addresses the proxy holds, as the instance reports them.
func (f frontEnd) addresses() []v1alpha1.SQLIPAddress {
	var addresses []v1alpha1.SQLIPAddress
	if f.public != nil {
		addresses = append(addresses, v1alpha1.SQLIPAddress{Type: sql.AddressPrimary, IPAddress: f.public.address.String()})
	}
	if f.private != nil {
		addresses = append(addresses, v1alpha1.SQLIPAddress{Type: sql.AddressPrivate, IPAddress: f.private.address.String()})
	}
	return addresses
}

// ensurePrivateSide gives an instance with a private network its block, and says what is still
// to be waited for. An instance without a private network gets nil. A network that has no
// private services connection is a failure of the instance.
func (r *SQLInstanceReconciler) ensurePrivateSide(ctx context.Context, instance *v1alpha1.SQLInstance) (*privateSide, string, error) {
	network, err := privateNetworkOf(instance)
	if err != nil {
		return nil, "", failf("%s", err.Error())
	}
	if network == "" {
		return nil, "", nil
	}
	if !r.Topology.NetworkBackend {
		return nil, "", failf("the instance has a private network, which this installation has no network backend for")
	}
	if err := r.checkConnection(ctx, instance, network); err != nil {
		return nil, "", err
	}
	block, err := r.ensureBlock(ctx, instance, network)
	if err != nil {
		return nil, "", err
	}
	instance.Status.ProducerSubnetwork = block.Name
	if waitingFor, err := blockWait(block); err != nil || waitingFor != "" {
		return nil, waitingFor, err
	}
	side, err := sideOf(block)
	if err != nil {
		return nil, "", failf("%s", err.Error())
	}
	side.routes, err = r.routesOf(ctx, instance, network, side)
	if err != nil {
		return nil, "", err
	}
	return &side, "", nil
}

// checkConnection fails an instance whose private network has no private services connection:
// the network has to be connected to the managed services before an instance can take an
// address in it.
func (r *SQLInstanceReconciler) checkConnection(ctx context.Context, instance *v1alpha1.SQLInstance, network string) error {
	connection := &v1alpha1.ServiceNetworkingConnection{}
	err := r.Client.Get(ctx, client.ObjectKey{Namespace: instance.Namespace, Name: network}, connection)
	switch {
	case apierrors.IsNotFound(err), err == nil && !connection.DeletionTimestamp.IsZero():
		return failf("network %q needs a private services connection: create one with its reserved range before the instance takes a private address in it", network)
	case err != nil:
		return err
	}
	return nil
}

// ensureBlock keeps the private block of an instance in place: a ProducerSubnetwork of its
// network's connection, in the range the instance names. A block never changes once made.
func (r *SQLInstanceReconciler) ensureBlock(ctx context.Context, instance *v1alpha1.SQLInstance, network string) (*v1alpha1.ProducerSubnetwork, error) {
	block := &v1alpha1.ProducerSubnetwork{ObjectMeta: metav1.ObjectMeta{Namespace: instance.Namespace, Name: blockName(instance.Spec.BackendName)}}
	var ownershipErr error
	err := ensureFrom(ctx, r.APIReader, r.Client, instance, block, func() {
		if block.ResourceVersion == "" {
			block.Spec = v1alpha1.ProducerSubnetworkSpec{
				Connection: network, Region: instance.Spec.Region, PrefixLength: privateBlockPrefix,
				Range: instance.Spec.Settings.IPConfiguration.AllocatedIPRange,
			}
		}
		ownershipErr = controllerutil.SetControllerReference(instance, block, r.Client.Scheme())
	})
	return block, firstError(err, ownershipErr)
}

// blockWait says what a block still waits for, or fails the instance when the block cannot be
// served: a range that does not exist or holds no room.
func blockWait(block *v1alpha1.ProducerSubnetwork) (string, error) {
	condition := apimeta.FindStatusCondition(block.Status.Conditions, v1alpha1.ConditionReady)
	switch {
	case condition == nil || block.Status.ObservedGeneration != block.Generation:
		return "the private block of the instance", nil
	case condition.Status == metav1.ConditionTrue:
		return "", nil
	case condition.Reason == v1alpha1.ReasonBackendFailed || condition.Reason == v1alpha1.ReasonBackendConflict:
		return "", failf("the instance cannot take its private block: %s", condition.Message)
	}
	return "the private block of the instance", nil
}

// sideOf reads the addresses the proxy of an instance takes from its block.
func sideOf(block *v1alpha1.ProducerSubnetwork) (privateSide, error) {
	cidr, err := netip.ParsePrefix(block.Status.CIDR)
	if err != nil || block.Status.Attachment == "" || block.Status.Gateway == "" {
		return privateSide{}, fmt.Errorf("the private block %s holds no usable block: %q", block.Name, block.Status.CIDR)
	}
	return privateSide{block: block, address: compute.GatewayAddress(cidr).Next()}, nil
}

// routesOf are the routes of the proxy to the subnetworks of the private network, through the
// gateway of the block: the replies to a client of the network take them.
func (r *SQLInstanceReconciler) routesOf(ctx context.Context, instance *v1alpha1.SQLInstance, network string, side privateSide) ([]kubeovn.Route, error) {
	subnetworks, err := subnetworksOf(ctx, r.Client, instance.Namespace, network)
	if err != nil {
		return nil, err
	}
	routes := make([]kubeovn.Route, 0, len(subnetworks))
	for i := range subnetworks {
		routes = append(routes, kubeovn.Route{Destination: subnetworks[i].Spec.IPCIDRRange, Gateway: side.block.Status.Gateway})
	}
	slices.SortFunc(routes, func(a, b kubeovn.Route) int { return strings.Compare(a.Destination, b.Destination) })
	return routes, nil
}

// ensureProxy keeps the front proxy of an instance in place.
func (r *SQLInstanceReconciler) ensureProxy(ctx context.Context, instance *v1alpha1.SQLInstance, front frontEnd) (*appsv1.Deployment, error) {
	deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: instance.Namespace, Name: proxyName(instance.Spec.BackendName)}}
	var ownershipErr error
	err := ensureFrom(ctx, r.APIReader, r.Client, instance, deployment, func() {
		r.shapeProxy(deployment, instance, front)
		ownershipErr = controllerutil.SetControllerReference(instance, deployment, r.Client.Scheme())
	})
	return deployment, firstError(err, ownershipErr)
}

// proxyAvailable tells whether the proxy runs as the Deployment now asks.
func proxyAvailable(deployment *appsv1.Deployment) bool {
	status := deployment.Status
	return status.ObservedGeneration >= deployment.Generation && status.Replicas == proxyReplicas &&
		status.UpdatedReplicas == proxyReplicas && status.AvailableReplicas == proxyReplicas
}

// shapeProxy sets on the Deployment of a proxy what an instance asks of it. It sets the fields
// one by one: the API server fills in others, which must not look like a change at every pass.
func (r *SQLInstanceReconciler) shapeProxy(deployment *appsv1.Deployment, instance *v1alpha1.SQLInstance, front frontEnd) {
	cluster := instance.Spec.BackendName
	ownerLabels, ownerAnnotations := ownerMarks(instance)
	selector := map[string]string{sqlProxyLabel: cluster}
	labels := map[string]string{"app.kubernetes.io/component": proxyComponent}
	for key, value := range selector {
		labels[key] = value
	}
	for key, value := range ownerLabels {
		labels[key] = value
	}
	deployment.Labels = mergeMaps(deployment.Labels, labels)
	spec := &deployment.Spec
	spec.Replicas = new(int32(proxyReplicas))
	spec.Strategy = appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType}
	spec.Selector = &metav1.LabelSelector{MatchLabels: selector}
	template := &spec.Template
	template.Labels = labels
	template.Annotations = mergeMaps(template.Annotations, ownerAnnotations, front.attachment())
	pod := &template.Spec
	pod.AutomountServiceAccountToken = new(false)
	pod.TerminationGracePeriodSeconds = new(int64(proxyGraceSeconds))
	pod.SecurityContext = &corev1.PodSecurityContext{
		RunAsNonRoot: new(true), RunAsUser: new(int64(proxyRunAs)), RunAsGroup: new(int64(proxyRunAs)),
		SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
	}
	if len(pod.Containers) != 1 {
		pod.Containers = make([]corev1.Container, 1)
	}
	container := &pod.Containers[0]
	r.shapeContainer(container, proxyContainerName)
	container.Args = append([]string{"sql-proxy"}, front.listeners()...)
	container.Args = append(container.Args,
		fmt.Sprintf("--target=%s.%s.svc:%d", cnpg.ReadWriteService(cluster), instance.Namespace, postgresPort),
		fmt.Sprintf("--health=$(%s):%d", podIPEnv, proxyHealthPort),
	)
	// The readiness endpoint answers on the address of the cluster network the kubelet probes, not
	// on the private and public addresses the proxy serves clients on.
	container.Env = []corev1.EnvVar{{Name: podIPEnv, ValueFrom: &corev1.EnvVarSource{
		FieldRef: &corev1.ObjectFieldSelector{APIVersion: "v1", FieldPath: "status.podIP"},
	}}}
	container.Ports = []corev1.ContainerPort{{Name: "health", ContainerPort: proxyHealthPort, Protocol: corev1.ProtocolTCP}}
	container.ReadinessProbe = &corev1.Probe{
		ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{
			Path: proxyHealthPath, Port: intstr.FromString("health"), Scheme: corev1.URISchemeHTTP,
		}},
		PeriodSeconds: 5, TimeoutSeconds: 3, SuccessThreshold: 1, FailureThreshold: 2,
	}
	container.Resources = corev1.ResourceRequirements{
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("25m"), corev1.ResourceMemory: resource.MustParse("32Mi")},
		Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1"), corev1.ResourceMemory: resource.MustParse("128Mi")},
	}
	container.SecurityContext = &corev1.SecurityContext{
		AllowPrivilegeEscalation: new(false), ReadOnlyRootFilesystem: new(true), RunAsNonRoot: new(true),
		Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
	}
	if front.public == nil {
		pod.InitContainers = nil
		return
	}
	if len(pod.InitContainers) != 1 {
		pod.InitContainers = make([]corev1.Container, 1)
	}
	r.shapeRoutes(&pod.InitContainers[0], front.public)
}

// shapeContainer sets on a container of a proxy the image of the platform.
func (r *SQLInstanceReconciler) shapeContainer(container *corev1.Container, name string) {
	container.Name, container.Image = name, r.SelfImage
	if r.SelfImagePullPolicy != "" {
		container.ImagePullPolicy = r.SelfImagePullPolicy
	}
}

// shapeRoutes sets the init container that gives the pod its public address and the routes of
// its replies. It changes the network of the pod, which takes CAP_NET_ADMIN, and announces the
// address with a packet socket, which takes CAP_NET_RAW: it holds those two and nothing else. A
// process that is not root has no effective capability in a container, whatever the container
// is granted, so this one runs as root; it does nothing but set the interface up and exits, and
// the proxy that serves the connections stays non-root, without either capability.
func (r *SQLInstanceReconciler) shapeRoutes(container *corev1.Container, public *publicSide) {
	r.shapeContainer(container, publicAddressContainerName)
	container.Args = []string{
		"sql-proxy-routes",
		fmt.Sprintf("--interface=%s", publicInterface),
		fmt.Sprintf("--address=%s", public.network),
		fmt.Sprintf("--gateway=%s", public.gateway),
	}
	container.Resources = corev1.ResourceRequirements{
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("10m"), corev1.ResourceMemory: resource.MustParse("16Mi")},
		Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("64Mi")},
	}
	container.SecurityContext = &corev1.SecurityContext{
		AllowPrivilegeEscalation: new(false), ReadOnlyRootFilesystem: new(true),
		RunAsNonRoot: new(false), RunAsUser: new(int64(0)), RunAsGroup: new(int64(0)),
		Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}, Add: []corev1.Capability{"NET_ADMIN", "NET_RAW"}},
	}
}

// listeners are the --listen flags of a proxy: the private address, open to the sources that
// reach the producer network, and the public one, open to the authorized networks only. Each is
// bound to its own interface: the pod is a host of both networks, which accepts a connection to
// an address on whichever interface it arrives, so a client of the external network that routes
// to the private address would otherwise get past the authorized networks.
func (f frontEnd) listeners() []string {
	var flags []string
	if f.public != nil {
		flags = append(flags, fmt.Sprintf("--listen=%s@%s=%s", netip.AddrPortFrom(f.public.address, postgresPort), publicInterface, strings.Join(f.public.authorized, ",")))
	}
	if f.private != nil {
		flags = append(flags, fmt.Sprintf("--listen=%s@%s", netip.AddrPortFrom(f.private.address, postgresPort), privateInterface))
	}
	return flags
}

// attachment are the annotations that join the pod of a proxy to the networks it holds an
// address on: the subnet of its block at a fixed address, with routes to the private network
// through the gateway of the block, and the external network, each under a name of its own: the
// listeners bind to them, and the init container finds the external interface by it.
func (f frontEnd) attachment() map[string]string {
	var attachments []string
	annotations := map[string]string{}
	if f.private != nil {
		block := f.private.block
		provider := kubeovn.Provider(block.Status.Attachment, block.Namespace)
		// Marshalling a list of strings cannot fail.
		encoded, _ := json.Marshal(f.private.routes)
		attachments = append(attachments, block.Namespace+"/"+block.Status.Attachment+"@"+privateInterface)
		annotations[kubeovn.IPAddressAnnotation(provider)] = f.private.address.String()
		annotations[kubeovn.RoutesAnnotation(provider)] = string(encoded)
	}
	if f.public != nil {
		attachments = append(attachments, f.public.attachment+"@"+publicInterface)
	}
	annotations[attachmentsAnnotation] = strings.Join(attachments, ",")
	return annotations
}

// mergeMaps sets keys on a map that may hold others, which are left alone.
func mergeMaps(current map[string]string, sets ...map[string]string) map[string]string {
	if current == nil {
		current = map[string]string{}
	}
	for _, set := range sets {
		for key, value := range set {
			current[key] = value
		}
	}
	return current
}

// instancesOfNetwork maps a subnetwork to the instances that take their private address in its
// network: their proxy routes to it.
func (r *SQLInstanceReconciler) instancesOfNetwork(ctx context.Context, object client.Object) []reconcile.Request {
	subnetwork, ok := object.(*v1alpha1.ComputeSubnetwork)
	if !ok {
		return nil
	}
	instances := &v1alpha1.SQLInstanceList{}
	if err := r.Client.List(ctx, instances, client.InNamespace(subnetwork.Namespace)); err != nil {
		return nil
	}
	var requests []reconcile.Request
	for i := range instances.Items {
		if network, _ := privateNetworkOf(&instances.Items[i]); network == subnetwork.Spec.Network {
			requests = append(requests, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: subnetwork.Namespace, Name: instances.Items[i].Name}})
		}
	}
	return requests
}
