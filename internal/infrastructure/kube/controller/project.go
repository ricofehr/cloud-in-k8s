// Package controller holds the reconcilers that turn the platform's custom resources into
// cluster state.
package controller

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	ctrlbuilder "sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

var errNamespaceConflict = errors.New("namespace conflict")

const (
	projectFinalizer = "cloudk8s.dev/project"
	// Project numbers are 12-digit, like Google's.
	minProjectNumber     = 100_000_000_000
	projectNumberSpan    = 900_000_000_000
	namespaceRecheckWait = 2 * time.Second
)

// ProjectReconciler gives each Project its namespace, its number and its initial IAM policy, and
// removes the namespace when the Project is deleted.
type ProjectReconciler struct {
	Client client.Client
	// APIReader reads straight from the API server, bypassing the cache.
	APIReader client.Reader
	// Grants are the rights bound in each project namespace; none on an installation that
	// serves no instance.
	Grants []RoleGrant
}

// RoleGrant gives a service account of the platform a ClusterRole inside project namespaces
// only: the installation binds that role nowhere, and the controller binds it in each project
// namespace it creates. This is how the platform holds, there and nowhere else, rights that
// would be the keys to the cluster if held on all of it.
type RoleGrant struct {
	// Role names the ClusterRole.
	Role string
	// ServiceAccount is the name of the service account, and Namespace where it lives.
	ServiceAccount string
	Namespace      string
}

// SetupWithManager registers the reconciler. Where it binds rights in project namespaces, a
// binding that is removed there brings its project back to be given it again.
func (r *ProjectReconciler) SetupWithManager(manager ctrl.Manager) error {
	builder := ctrl.NewControllerManagedBy(manager).
		For(&v1alpha1.Project{}).
		Owns(&corev1.Namespace{})
	if len(r.Grants) > 0 {
		removed := predicate.Funcs{
			CreateFunc:  func(event.CreateEvent) bool { return false },
			UpdateFunc:  func(event.UpdateEvent) bool { return false },
			GenericFunc: func(event.GenericEvent) bool { return false },
		}
		builder = builder.Watches(&rbacv1.RoleBinding{}, handler.EnqueueRequestsFromMapFunc(r.projectOfBinding), ctrlbuilder.WithPredicates(removed))
	}
	return builder.Complete(r)
}

// projectOfBinding maps a binding the reconciler made to the project it made it for. The label
// alone is not trusted, which anyone who binds roles in a namespace of their own can set: the
// binding must be one of the grants, in the namespace of the project it names.
func (r *ProjectReconciler) projectOfBinding(_ context.Context, binding client.Object) []reconcile.Request {
	project := binding.GetLabels()[v1alpha1.ProjectIDLabel]
	granted := slices.ContainsFunc(r.Grants, func(grant RoleGrant) bool { return grant.Role == binding.GetName() })
	if project == "" || !granted || binding.GetNamespace() != v1alpha1.ProjectNamespace(project) {
		return nil
	}
	return []reconcile.Request{{NamespacedName: client.ObjectKey{Name: project}}}
}

// Reconcile drives one Project towards its desired state.
func (r *ProjectReconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	project := &v1alpha1.Project{}
	if err := r.Client.Get(ctx, request.NamespacedName, project); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !project.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, project)
	}
	if controllerutil.AddFinalizer(project, projectFinalizer) {
		if err := r.Client.Update(ctx, project); err != nil {
			return ctrl.Result{}, err
		}
	}
	if err := r.ensureNamespace(ctx, project); err != nil {
		if errors.Is(err, errNamespaceConflict) {
			return ctrl.Result{}, r.markFailed(ctx, project, err)
		}
		return ctrl.Result{}, err
	}
	if err := r.ensureGrants(ctx, project); err != nil {
		return ctrl.Result{}, err
	}
	if err := r.ensurePolicy(ctx, project); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, r.markReady(ctx, project)
}

func (r *ProjectReconciler) finalize(ctx context.Context, project *v1alpha1.Project) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(project, projectFinalizer) {
		return ctrl.Result{}, nil
	}
	namespace := &corev1.Namespace{}
	err := r.Client.Get(ctx, client.ObjectKey{Name: v1alpha1.ProjectNamespace(project.Name)}, namespace)
	switch {
	case apierrors.IsNotFound(err):
		controllerutil.RemoveFinalizer(project, projectFinalizer)
		return ctrl.Result{}, r.Client.Update(ctx, project)
	case err != nil:
		return ctrl.Result{}, err
	case !metav1.IsControlledBy(namespace, project):
		// The namespace was never this project's (see errNamespaceConflict): leave it alone and
		// let the project go.
		controllerutil.RemoveFinalizer(project, projectFinalizer)
		return ctrl.Result{}, r.Client.Update(ctx, project)
	}
	if namespace.DeletionTimestamp.IsZero() {
		if err := r.Client.Delete(ctx, namespace); err != nil && !apierrors.IsNotFound(err) {
			return ctrl.Result{}, err
		}
	}
	return ctrl.Result{RequeueAfter: namespaceRecheckWait}, nil
}

func (r *ProjectReconciler) ensureNamespace(ctx context.Context, project *v1alpha1.Project) error {
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name:   v1alpha1.ProjectNamespace(project.Name),
		Labels: map[string]string{v1alpha1.ProjectIDLabel: project.Name},
	}}
	if err := controllerutil.SetControllerReference(project, namespace, r.Client.Scheme()); err != nil {
		return err
	}
	err := r.Client.Create(ctx, namespace)
	if !apierrors.IsAlreadyExists(err) {
		return err
	}
	existing := &corev1.Namespace{}
	if err := r.Client.Get(ctx, client.ObjectKeyFromObject(namespace), existing); err != nil {
		return err
	}
	if !metav1.IsControlledBy(existing, project) {
		return fmt.Errorf("%w: namespace %s already exists and does not belong to project %s",
			errNamespaceConflict, existing.Name, project.Name)
	}
	return nil
}

// ensureGrants binds, in the namespace of a project, the rights the platform needs there to run
// instances. A project is ready only once they are in place.
func (r *ProjectReconciler) ensureGrants(ctx context.Context, project *v1alpha1.Project) error {
	for _, grant := range r.Grants {
		binding := &rbacv1.RoleBinding{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: v1alpha1.ProjectNamespace(project.Name), Name: grant.Role,
				Labels: map[string]string{v1alpha1.ProjectIDLabel: project.Name},
			},
			RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: grant.Role},
			Subjects: []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Name: grant.ServiceAccount, Namespace: grant.Namespace}},
		}
		err := r.APIReader.Get(ctx, client.ObjectKeyFromObject(binding), &rbacv1.RoleBinding{})
		if err == nil {
			continue
		}
		if !apierrors.IsNotFound(err) {
			return err
		}
		if err := r.Client.Create(ctx, binding); client.IgnoreAlreadyExists(err) != nil {
			return err
		}
	}
	return nil
}

// markFailed records that the project can never be provisioned. It is terminal: the project
// stays as it is until it is deleted.
func (r *ProjectReconciler) markFailed(ctx context.Context, project *v1alpha1.Project, cause error) error {
	changed := apimeta.SetStatusCondition(&project.Status.Conditions, metav1.Condition{
		Type: v1alpha1.ConditionReady, Status: metav1.ConditionFalse, Reason: v1alpha1.ReasonNamespaceConflict,
		Message: cause.Error(), ObservedGeneration: project.Generation,
	})
	if !changed {
		return nil
	}
	return r.Client.Status().Update(ctx, project)
}

// ensurePolicy creates the project's policy with its creator as owner. An existing policy is
// never touched: from then on it belongs to the project's administrators.
func (r *ProjectReconciler) ensurePolicy(ctx context.Context, project *v1alpha1.Project) error {
	policy := &v1alpha1.IAMPolicy{ObjectMeta: metav1.ObjectMeta{
		Namespace: v1alpha1.ProjectNamespace(project.Name), Name: v1alpha1.ProjectPolicyName,
	}}
	if project.Spec.Creator != "" && project.Spec.CreatorUniqueID != "" {
		member := iam.ServiceAccountMember(project.Spec.Creator)
		policy.Spec.Bindings = []v1alpha1.PolicyBinding{{Role: "roles/owner", Members: []string{member}}}
		policy.Spec.MemberIDs = map[string]string{member: project.Spec.CreatorUniqueID}
	}
	if err := r.Client.Create(ctx, policy); err != nil && !apierrors.IsAlreadyExists(err) {
		return err
	}
	return nil
}

func (r *ProjectReconciler) markReady(ctx context.Context, project *v1alpha1.Project) error {
	if project.Status.ProjectNumber != 0 && apimeta.IsStatusConditionTrue(project.Status.Conditions, v1alpha1.ConditionReady) {
		return nil
	}
	if project.Status.ProjectNumber == 0 {
		number, err := r.allocateNumber(ctx)
		if err != nil {
			return err
		}
		project.Status.ProjectNumber = number
	}
	project.Status.Namespace = v1alpha1.ProjectNamespace(project.Name)
	apimeta.SetStatusCondition(&project.Status.Conditions, metav1.Condition{
		Type: v1alpha1.ConditionReady, Status: metav1.ConditionTrue, Reason: "Provisioned",
		Message: "namespace and IAM policy exist", ObservedGeneration: project.Generation,
	})
	return r.Client.Status().Update(ctx, project)
}

// allocateNumber draws a random project number that no other project holds. It reads the
// projects from the API server rather than from the cache, which may not have seen the number
// given to the previous project yet.
func (r *ProjectReconciler) allocateNumber(ctx context.Context) (int64, error) {
	projects := &v1alpha1.ProjectList{}
	if err := r.APIReader.List(ctx, projects); err != nil {
		return 0, err
	}
	taken := make(map[int64]bool, len(projects.Items))
	for i := range projects.Items {
		taken[projects.Items[i].Status.ProjectNumber] = true
	}
	for {
		offset, err := rand.Int(rand.Reader, big.NewInt(projectNumberSpan))
		if err != nil {
			return 0, err
		}
		if number := minProjectNumber + offset.Int64(); !taken[number] {
			return number, nil
		}
	}
}
