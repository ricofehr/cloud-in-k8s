package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubeovn"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
)

// A security group reports a checksum of the rules it applied, not which version of its spec
// that was. The reconciler therefore keeps notes on the group, as annotations:
//   - the hash of the rules it wrote, what the group reported just before, and when;
//   - the report it last saw and since when, to tell a report that has settled from one that
//     is about to be replaced by that of a newer write;
//   - the hash and the report it last declared in force, which also recognises rules brought
//     back to a state the group already applied.
const (
	rulesHashAnnotation      = "cloudk8s.dev/rules-hash"
	reportBeforeAnnotation   = "cloudk8s.dev/report-before-change"
	changedAtAnnotation      = "cloudk8s.dev/changed-at"
	reportObservedAnnotation = "cloudk8s.dev/report-observed"
	observedAtAnnotation     = "cloudk8s.dev/observed-at"
	appliedHashAnnotation    = "cloudk8s.dev/rules-applied"
	appliedReportAnnotation  = "cloudk8s.dev/report-applied"

	// DefaultSettle is how long a report must stay unchanged before its rules count as in force.
	DefaultSettle = 3 * time.Second
	// syncFailureAfter is how long a group may report a failed sync before its rules are
	// reported as refused by the backend.
	syncFailureAfter = time.Minute
)

// NetworkReconciler gives each ComputeNetwork its VPC and its security groups, which carry
// the firewall rules of the network, creates the subnetworks of an auto mode network, and
// gives the network the NAT gateway its Cloud NAT and external addresses go through, with the
// routes of its VPC, and the consumer side of the peering of its Service Networking connection.
type NetworkReconciler struct {
	Client client.Client
	// APIReader reads a gateway from the cluster itself, for the addresses it last carried.
	APIReader client.Reader
	Topology  compute.Topology
	// ExternalSubnet names the cluster network gateways take external addresses from; empty
	// when there is none.
	ExternalSubnet string
	// NewID draws the numeric id of the subnetworks made for auto mode networks.
	NewID func() (uint64, error)
	Now   func() time.Time
	// Settle is how long a security group's report must stay unchanged before its rules count
	// as in force.
	Settle time.Duration
}

// SetupWithManager registers the reconciler.
func (r *NetworkReconciler) SetupWithManager(manager ctrl.Manager) error {
	networkOf := func(namespace, network string) []reconcile.Request {
		return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: namespace, Name: network}}}
	}
	return ctrl.NewControllerManagedBy(manager).
		For(&v1alpha1.ComputeNetwork{}).
		Watches(&v1alpha1.ComputeSubnetwork{}, handler.EnqueueRequestsFromMapFunc(func(_ context.Context, object client.Object) []reconcile.Request {
			return networkOf(object.GetNamespace(), object.(*v1alpha1.ComputeSubnetwork).Spec.Network)
		})).
		Watches(&v1alpha1.ComputeInstance{}, handler.EnqueueRequestsFromMapFunc(func(_ context.Context, object client.Object) []reconcile.Request {
			return networkOf(object.GetNamespace(), object.(*v1alpha1.ComputeInstance).Spec.NetworkInterface.Network)
		})).
		Watches(&v1alpha1.ComputeFirewall{}, handler.EnqueueRequestsFromMapFunc(func(_ context.Context, object client.Object) []reconcile.Request {
			return networkOf(object.GetNamespace(), object.(*v1alpha1.ComputeFirewall).Spec.Network)
		})).
		Watches(&v1alpha1.ComputeRouter{}, handler.EnqueueRequestsFromMapFunc(func(_ context.Context, object client.Object) []reconcile.Request {
			return networkOf(object.GetNamespace(), object.(*v1alpha1.ComputeRouter).Spec.Network)
		})).
		Watches(&v1alpha1.ServiceNetworkingConnection{}, handler.EnqueueRequestsFromMapFunc(func(_ context.Context, object client.Object) []reconcile.Request {
			return networkOf(object.GetNamespace(), object.GetName())
		})).
		Watches(&v1alpha1.ComputeGlobalAddress{}, handler.EnqueueRequestsFromMapFunc(func(_ context.Context, object client.Object) []reconcile.Request {
			return networkOf(object.GetNamespace(), object.(*v1alpha1.ComputeGlobalAddress).Spec.Network)
		})).
		Watches(&kubeovn.Vpc{}, handler.EnqueueRequestsFromMapFunc(ownerRequest("ComputeNetwork"))).
		Watches(&kubeovn.SecurityGroup{}, handler.EnqueueRequestsFromMapFunc(ownerRequest("ComputeNetwork"))).
		Watches(&kubeovn.VpcNatGateway{}, handler.EnqueueRequestsFromMapFunc(ownerRequest("ComputeNetwork"))).
		Watches(&kubeovn.IptablesEIP{}, handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, object client.Object) []reconcile.Request {
			gateway := &kubeovn.VpcNatGateway{}
			if r.Client.Get(ctx, client.ObjectKey{Name: object.(*kubeovn.IptablesEIP).Spec.NatGwDp}, gateway) != nil {
				return nil
			}
			return ownerRequest("ComputeNetwork")(ctx, gateway)
		})).
		Complete(r)
}

// Reconcile drives one network, and the firewall rules that belong to it, towards their
// desired state.
func (r *NetworkReconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	network := &v1alpha1.ComputeNetwork{}
	if err := r.Client.Get(ctx, request.NamespacedName, network); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, r.releaseOrphanFirewalls(ctx, request.NamespacedName)
		}
		return ctrl.Result{}, err
	}
	if !network.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, network)
	}
	if controllerutil.AddFinalizer(network, computeFinalizer) {
		if err := r.Client.Update(ctx, network); err != nil {
			return ctrl.Result{}, err
		}
	}
	waitingFor, err := r.provision(ctx, network)
	retryAfter, err := settle(network, waitingFor, err)
	if err != nil {
		return ctrl.Result{}, err
	}
	if err := r.Client.Status().Update(ctx, network); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: retryAfter}, nil
}

// provision creates what the network needs and reports what it is still waiting for, if anything.
func (r *NetworkReconciler) provision(ctx context.Context, network *v1alpha1.ComputeNetwork) (waitingFor string, err error) {
	vpc := &kubeovn.Vpc{ObjectMeta: metav1.ObjectMeta{Name: backendName(network)}}
	// The routes of the VPC are written by the gateway step, once the VPC exists.
	if err := ensure(ctx, r.Client, network, vpc, func() {}); err != nil {
		return "", err
	}
	// A firewall rule the backend refuses must not hold back the gateway and the routes, which
	// decide what leaves the network.
	firewallsInForce, firewallErr := r.reconcileFirewalls(ctx, network)
	if err := r.ensureAutoSubnetworks(ctx, network); err != nil {
		return "", err
	}
	peering, err := r.peeringOf(ctx, network)
	if err != nil {
		return "", err
	}
	if err := errors.Join(firewallErr, r.reconcileGateway(ctx, network, peering.ranges), r.writePeering(ctx, network, peering)); err != nil {
		return "", err
	}
	switch {
	case vpc.Status.Router == "":
		return "the VPC", nil
	case !firewallsInForce:
		return "the security groups", nil
	}
	return "", nil
}

func (r *NetworkReconciler) firewallsOf(ctx context.Context, namespace, network string) ([]v1alpha1.ComputeFirewall, error) {
	all := &v1alpha1.ComputeFirewallList{}
	if err := r.Client.List(ctx, all, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all.Items, func(firewall v1alpha1.ComputeFirewall) bool { return firewall.Spec.Network != network }), nil
}

// withinBudget splits the rules of a network into those the backend can carry together and
// those that do not fit, oldest first: the API refuses a rule that does not fit, so this only
// decides between rules written at the same moment.
func withinBudget(firewalls []*v1alpha1.ComputeFirewall) (accepted []compute.Firewall, rejected []*v1alpha1.ComputeFirewall) {
	for _, firewall := range firewalls {
		accepted = append(accepted, store.FirewallFromObject(firewall))
	}
	if compute.CheckNetworkRules(accepted) == nil {
		return accepted, nil
	}
	slices.SortStableFunc(firewalls, func(a, b *v1alpha1.ComputeFirewall) int {
		return a.CreationTimestamp.Compare(b.CreationTimestamp.Time)
	})
	accepted = nil
	for _, firewall := range firewalls {
		candidate := append(slices.Clone(accepted), store.FirewallFromObject(firewall))
		if compute.CheckNetworkRules(candidate) != nil {
			rejected = append(rejected, firewall)
			continue
		}
		accepted = candidate
	}
	return accepted, rejected
}

// reconcileFirewalls rewrites the security groups of a network from all its firewall rules,
// then tells each rule whether it is in force. It reports whether every group is.
func (r *NetworkReconciler) reconcileFirewalls(ctx context.Context, network *v1alpha1.ComputeNetwork) (inForce bool, err error) {
	firewalls, err := r.firewallsOf(ctx, network.Namespace, network.Name)
	if err != nil {
		return false, err
	}
	var live []*v1alpha1.ComputeFirewall
	for i := range firewalls {
		firewall := &firewalls[i]
		if !firewall.DeletionTimestamp.IsZero() {
			continue
		}
		if controllerutil.AddFinalizer(firewall, computeFinalizer) {
			if err := r.Client.Update(ctx, firewall); err != nil {
				return false, err
			}
		}
		live = append(live, firewall)
	}
	rules, rejected := withinBudget(live)
	inForce, err = r.writeSecurityGroups(ctx, network, compute.PlanSecurity(rules))
	if err != nil && !reportable(err) {
		return false, err
	}
	return inForce, firstError(r.reportFirewalls(ctx, firewalls, rejected, inForce, err), err)
}

// writeSecurityGroups brings the security groups of a network to a plan and reports whether
// every one of them has it in force.
func (r *NetworkReconciler) writeSecurityGroups(ctx context.Context, network *v1alpha1.ComputeNetwork, plan compute.SecurityPlan) (inForce bool, err error) {
	groupNames := map[string]string{}
	for tag := range plan.Tags {
		groupNames[tag] = suffixedName(network, tag)
	}
	desired := map[string]bool{backendName(network): true}
	inForce, err = r.ensureSecurityGroup(ctx, network, backendName(network), plan.Base, groupNames)
	if err != nil {
		return false, err
	}
	for _, tag := range slices.Sorted(maps.Keys(plan.Tags)) {
		desired[groupNames[tag]] = true
		synced, err := r.ensureSecurityGroup(ctx, network, groupNames[tag], plan.Tags[tag], groupNames)
		if err != nil {
			return false, err
		}
		inForce = inForce && synced
	}
	keep := func(object client.Object) bool { return desired[object.GetName()] }
	if _, err := removeOwned(ctx, r.Client, network, &kubeovn.SecurityGroupList{}, keep); err != nil {
		return false, err
	}
	network.Status.SecurityGroup, network.Status.TagSecurityGroups = backendName(network), groupNames
	return inForce, nil
}

func securityGroupRules(rules []compute.SecurityRule, groupNames map[string]string) (ingress, egress []kubeovn.SecurityGroupRule) {
	for _, rule := range rules {
		converted := kubeovn.SecurityGroupRule{
			IPVersion: kubeovn.IPVersion4, Protocol: rule.Protocol, Priority: rule.Rank, Policy: kubeovn.PolicyDrop,
			RemoteType: kubeovn.RemoteTypeAddress, RemoteAddress: rule.RemoteRange,
			PortRangeMin: rule.PortMin, PortRangeMax: rule.PortMax,
		}
		if rule.Allow {
			converted.Policy = kubeovn.PolicyAllow
		}
		if rule.RemoteTag != "" {
			converted.RemoteType, converted.RemoteSecurityGroup = kubeovn.RemoteTypeSecurityGroup, groupNames[rule.RemoteTag]
		}
		if rule.Ingress {
			ingress = append(ingress, converted)
		} else {
			egress = append(egress, converted)
		}
	}
	return ingress, egress
}

func syncReport(group *kubeovn.SecurityGroup) string {
	return group.Status.IngressMd5 + "/" + group.Status.EgressMd5
}

func rulesHash(ingress, egress []kubeovn.SecurityGroupRule) string {
	// Marshalling the mirrored rule type cannot fail.
	raw, _ := json.Marshal([][]kubeovn.SecurityGroupRule{ingress, egress})
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

// ensureSecurityGroup writes one security group and reports whether its rules are in force.
func (r *NetworkReconciler) ensureSecurityGroup(ctx context.Context, network *v1alpha1.ComputeNetwork, name string, rules []compute.SecurityRule, groupNames map[string]string) (inForce bool, err error) {
	ingress, egress := securityGroupRules(rules, groupNames)
	hash := rulesHash(ingress, egress)
	group := &kubeovn.SecurityGroup{ObjectMeta: metav1.ObjectMeta{Name: name}}
	err = ensure(ctx, r.Client, network, group, func() {
		if group.Annotations[rulesHashAnnotation] == hash {
			return
		}
		group.Spec.IngressRules, group.Spec.EgressRules = ingress, egress
		group.Annotations[rulesHashAnnotation] = hash
		group.Annotations[reportBeforeAnnotation] = syncReport(group)
		group.Annotations[changedAtAnnotation] = r.Now().UTC().Format(time.RFC3339)
	})
	if err != nil {
		return false, err
	}
	return r.rulesInForce(ctx, group, hash)
}

// since tells how long ago the time noted in an annotation was; a note that cannot be read
// counts as long ago, so that it never holds anything back for ever.
func (r *NetworkReconciler) since(group *kubeovn.SecurityGroup, annotation string) time.Duration {
	noted, err := time.Parse(time.RFC3339Nano, group.Annotations[annotation])
	if err != nil {
		return syncFailureAfter + time.Second
	}
	return r.Now().Sub(noted)
}

// rulesInForce tells whether a security group has applied the rules of the given hash,
// keeping the notes described above up to date.
func (r *NetworkReconciler) rulesInForce(ctx context.Context, group *kubeovn.SecurityGroup, hash string) (bool, error) {
	if group.Status.PortGroup == "" {
		return false, nil
	}
	if !group.Status.IngressLastSyncSuccess || !group.Status.EgressLastSyncSuccess {
		if r.since(group, changedAtAnnotation) > syncFailureAfter {
			return false, failf("the network backend could not apply the firewall rules (security group %s)", group.Name)
		}
		return false, nil
	}
	report, notes := syncReport(group), group.Annotations
	if notes[appliedHashAnnotation] == hash && notes[appliedReportAnnotation] == report {
		return true, nil
	}
	if report == notes[reportBeforeAnnotation] {
		// The group still reports what it did before the rules were written.
		return false, nil
	}
	before := group.DeepCopy()
	settled := notes[reportObservedAnnotation] == report && r.since(group, observedAtAnnotation) >= r.Settle
	if settled {
		notes[appliedHashAnnotation], notes[appliedReportAnnotation] = hash, report
	} else if notes[reportObservedAnnotation] != report {
		notes[reportObservedAnnotation] = report
		notes[observedAtAnnotation] = r.Now().UTC().Format(time.RFC3339Nano)
	} else {
		return false, nil
	}
	return settled, r.Client.Patch(ctx, group, client.MergeFrom(before))
}

// reportFirewalls records on each rule of a network whether it is in force, refused, or still
// waited for, and lets go of the rules being deleted once the groups no longer carry them.
func (r *NetworkReconciler) reportFirewalls(ctx context.Context, firewalls []v1alpha1.ComputeFirewall, rejected []*v1alpha1.ComputeFirewall, inForce bool, failure error) error {
	for i := range firewalls {
		firewall := &firewalls[i]
		if !firewall.DeletionTimestamp.IsZero() {
			if inForce && controllerutil.RemoveFinalizer(firewall, computeFinalizer) {
				if err := r.Client.Update(ctx, firewall); err != nil {
					return client.IgnoreNotFound(err)
				}
			}
			continue
		}
		var changed bool
		switch {
		case slices.Contains(rejected, firewall):
			changed = markFailed(firewall, failf("the rule does not fit with the other rules of network %q: %s",
				firewall.Spec.Network, compute.CheckNetworkRules(rulesOf(firewalls))))
		case failure != nil:
			changed = markFailed(firewall, failure)
		case inForce:
			changed = markReady(firewall, "the rule is in force")
		default:
			changed = markProvisioning(firewall, "waiting for the security groups")
		}
		if changed {
			if err := r.Client.Status().Update(ctx, firewall); err != nil {
				return err
			}
		}
	}
	return nil
}

// rulesOf returns the firewall rules that are not being deleted.
func rulesOf(firewalls []v1alpha1.ComputeFirewall) []compute.Firewall {
	var rules []compute.Firewall
	for i := range firewalls {
		if firewalls[i].DeletionTimestamp.IsZero() {
			rules = append(rules, store.FirewallFromObject(&firewalls[i]))
		}
	}
	return rules
}

// releaseOrphanFirewalls handles the firewall rules naming a network that does not exist:
// those being deleted are let go, the others are told why they cannot take effect.
func (r *NetworkReconciler) releaseOrphanFirewalls(ctx context.Context, network types.NamespacedName) error {
	firewalls, err := r.firewallsOf(ctx, network.Namespace, network.Name)
	if err != nil {
		return err
	}
	for i := range firewalls {
		firewall := &firewalls[i]
		switch {
		case !firewall.DeletionTimestamp.IsZero():
			if controllerutil.RemoveFinalizer(firewall, computeFinalizer) {
				if err := r.Client.Update(ctx, firewall); err != nil {
					return client.IgnoreNotFound(err)
				}
			}
		case markFailed(firewall, failf("network %q does not exist", network.Name)):
			if err := r.Client.Status().Update(ctx, firewall); err != nil {
				return err
			}
		}
	}
	return nil
}

// ensureAutoSubnetworks creates, for an auto mode network, one subnetwork per region.
func (r *NetworkReconciler) ensureAutoSubnetworks(ctx context.Context, network *v1alpha1.ComputeNetwork) error {
	if !network.Spec.AutoCreateSubnetworks {
		return nil
	}
	for _, region := range r.Topology.Regions {
		subnetwork := &v1alpha1.ComputeSubnetwork{ObjectMeta: metav1.ObjectMeta{
			Namespace: network.Namespace, Name: compute.ObjectKey(region.Name, network.Name),
		}}
		err := r.Client.Get(ctx, client.ObjectKeyFromObject(subnetwork), subnetwork)
		if err == nil {
			continue
		}
		if !apierrors.IsNotFound(err) {
			return err
		}
		id, err := r.NewID()
		if err != nil {
			return err
		}
		subnetwork.Spec = v1alpha1.ComputeSubnetworkSpec{
			ID: formatID(id), Name: network.Name, Region: region.Name, Network: network.Name,
			IPCIDRRange: region.AutoSubnetRange.String(), Automatic: true,
		}
		if err := controllerutil.SetControllerReference(network, subnetwork, r.Client.Scheme()); err != nil {
			return err
		}
		if err := r.Client.Create(ctx, subnetwork); err != nil && !apierrors.IsAlreadyExists(err) {
			return err
		}
	}
	return nil
}

// finalize removes what was made for a network once nothing uses it any more.
func (r *NetworkReconciler) finalize(ctx context.Context, network *v1alpha1.ComputeNetwork) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(network, computeFinalizer) {
		return ctrl.Result{}, nil
	}
	// The gateway goes first: its pod holds an address in a subnetwork, whose backend is not
	// released while it does, and it lives inside the VPC, which must outlast it.
	gatewayGone, err := removeOwned(ctx, r.Client, network, &kubeovn.VpcNatGatewayList{}, nil)
	if err != nil {
		return ctrl.Result{}, err
	}
	if !gatewayGone {
		return ctrl.Result{RequeueAfter: backendRecheck}, nil
	}
	dependents, err := r.releaseDependents(ctx, network)
	if err != nil {
		return ctrl.Result{}, err
	}
	if dependents {
		return ctrl.Result{RequeueAfter: backendRecheck}, nil
	}
	groupsGone, err := removeOwned(ctx, r.Client, network, &kubeovn.SecurityGroupList{}, nil)
	if err != nil {
		return ctrl.Result{}, err
	}
	vpcGone, err := removeOwned(ctx, r.Client, network, &kubeovn.VpcList{}, nil)
	if err != nil {
		return ctrl.Result{}, err
	}
	if !groupsGone || !vpcGone {
		return ctrl.Result{RequeueAfter: backendRecheck}, nil
	}
	controllerutil.RemoveFinalizer(network, computeFinalizer)
	return ctrl.Result{}, r.Client.Update(ctx, network)
}

// releaseDependents deletes the subnetworks a network made for itself, lets go of its
// firewall rules that are being deleted, and reports whether subnetworks, routers or live
// firewall rules remain: their backend objects live inside the VPC, which must outlast them,
// and a rule must never outlive its network to meet a later one of the same name.
func (r *NetworkReconciler) releaseDependents(ctx context.Context, network *v1alpha1.ComputeNetwork) (remaining bool, err error) {
	subnetworks := &v1alpha1.ComputeSubnetworkList{}
	if err := r.Client.List(ctx, subnetworks, client.InNamespace(network.Namespace)); err != nil {
		return false, err
	}
	for i := range subnetworks.Items {
		subnetwork := &subnetworks.Items[i]
		if subnetwork.Spec.Network != network.Name {
			continue
		}
		remaining = true
		if subnetwork.Spec.Automatic && subnetwork.DeletionTimestamp.IsZero() {
			if err := r.Client.Delete(ctx, subnetwork); client.IgnoreNotFound(err) != nil {
				return false, err
			}
		}
	}
	routers := &v1alpha1.ComputeRouterList{}
	if err := r.Client.List(ctx, routers, client.InNamespace(network.Namespace)); err != nil {
		return false, err
	}
	for i := range routers.Items {
		remaining = remaining || routers.Items[i].Spec.Network == network.Name
	}
	firewalls, err := r.firewallsOf(ctx, network.Namespace, network.Name)
	if err != nil {
		return false, err
	}
	for i := range firewalls {
		firewall := &firewalls[i]
		if firewall.DeletionTimestamp.IsZero() {
			// A rule written while the network was being deleted: the network waits for it.
			remaining = true
			continue
		}
		if controllerutil.RemoveFinalizer(firewall, computeFinalizer) {
			if err := r.Client.Update(ctx, firewall); client.IgnoreNotFound(err) != nil {
				return false, err
			}
		}
	}
	return remaining, nil
}
