package controller

import (
	"context"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cnpg"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

const (
	// roleUserKey and rolePasswordKey are the keys of the basic-auth Secret CloudNativePG reads
	// the password of a managed role from.
	roleUserKey     = "username"
	rolePasswordKey = "password"
)

// SQLUserReconciler gives each SQLUser the Secret holding the password verifier of its role, and
// reports the user in force once CloudNativePG applied the role. The role itself is declared by
// the reconciler of the instance, the only writer of the managed roles of a Cluster.
type SQLUserReconciler struct {
	Client client.Client
	// APIReader reads the Cluster and the Secret from the cluster itself, which the reconcilers
	// keep no cache of.
	APIReader client.Reader
	// RightsGrace is how long after its creation a user that is refused its Secret waits for the
	// rights of the controller in its project namespace to be in force.
	RightsGrace time.Duration
}

// SetupWithManager registers the reconciler.
func (r *SQLUserReconciler) SetupWithManager(manager ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(manager).For(&v1alpha1.SQLUser{}).Complete(r)
}

// Reconcile drives one user towards its desired state.
func (r *SQLUserReconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	user := &v1alpha1.SQLUser{}
	if err := r.Client.Get(ctx, request.NamespacedName, user); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !user.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, user)
	}
	if controllerutil.AddFinalizer(user, computeFinalizer) {
		if err := r.Client.Update(ctx, user); err != nil {
			return ctrl.Result{}, err
		}
	}
	waitingFor, err := r.provision(ctx, user)
	retryAfter, err := settle(user, waitingFor, err)
	if err != nil {
		return ctrl.Result{}, err
	}
	if err := r.Client.Status().Update(ctx, user); err != nil {
		return ctrl.Result{}, err
	}
	if retryAfter == 0 {
		retryAfter = sqlResync
	}
	return ctrl.Result{RequeueAfter: retryAfter}, nil
}

// provision makes the password Secret of a user and says what is still to be done before
// CloudNativePG reports its role applied.
func (r *SQLUserReconciler) provision(ctx context.Context, user *v1alpha1.SQLUser) (string, error) {
	cluster, err := clusterOf(ctx, r.Client, r.APIReader, user, user.Spec.Instance)
	if err != nil {
		return "", err
	}
	if cluster == nil {
		return "the database cluster of the instance", nil
	}
	var password *corev1.Secret
	if user.Spec.PasswordVerifier != "" {
		password = &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: user.Namespace, Name: userSecretName(cluster.Name, user.Spec.Name)}}
		var ownershipErr error
		err := ensureFrom(ctx, r.APIReader, r.Client, user, password, func() {
			password.Type = corev1.SecretTypeBasicAuth
			password.Labels[cnpg.ReloadLabel] = labelTrue
			password.Data = map[string][]byte{roleUserKey: []byte(user.Spec.Name), rolePasswordKey: []byte(user.Spec.PasswordVerifier)}
			ownershipErr = controllerutil.SetControllerReference(user, password, r.Client.Scheme())
		})
		if err = firstError(err, ownershipErr); err != nil {
			return refusedInNewNamespace(err, user.CreationTimestamp.Time, r.RightsGrace)
		}
	}
	if err := roleFailure(cluster, user.Spec.Name); err != nil {
		return "", err
	}
	return roleWait(cluster, user.Spec.Name, cnpg.EnsurePresent, password), nil
}

// finalize waits for the role of the user to be dropped, then deletes its Secret and remembers the
// deletion. When the
// instance or its Cluster is gone or going, the role goes with the servers.
func (r *SQLUserReconciler) finalize(ctx context.Context, user *v1alpha1.SQLUser) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(user, computeFinalizer) {
		return ctrl.Result{}, nil
	}
	cluster, waiting, err := r.dropRole(ctx, user)
	if err == nil && !waiting {
		err = r.release(ctx, user, cluster)
	}
	if err != nil && !namespaceBeingDeleted(ctx, r.Client, user.Namespace, err) {
		return ctrl.Result{}, err
	}
	if err == nil && waiting {
		return ctrl.Result{RequeueAfter: backendRecheck}, nil
	}
	controllerutil.RemoveFinalizer(user, computeFinalizer)
	return ctrl.Result{}, r.Client.Update(ctx, user)
}

// dropRole reports whether the role of a user is still to be dropped, with the Cluster that holds
// it, nil once the instance or its Cluster is gone or going. The reconciler of the instance
// declares the role absent, on seeing the user deleted.
func (r *SQLUserReconciler) dropRole(ctx context.Context, user *v1alpha1.SQLUser) (*cnpg.Cluster, bool, error) {
	cluster, err := clusterOf(ctx, r.Client, r.APIReader, user, user.Spec.Instance)
	if err != nil || cluster == nil {
		return nil, false, err
	}
	return cluster, roleWait(cluster, user.Spec.Name, cnpg.EnsureAbsent, nil) != "", nil
}

// release deletes the Secret of a user whose role is dropped, and remembers on the instance that
// the user is deleted.
func (r *SQLUserReconciler) release(ctx context.Context, user *v1alpha1.SQLUser, cluster *cnpg.Cluster) error {
	if err := r.removePassword(ctx, user, cluster); err != nil {
		return err
	}
	return recordDeletedUser(ctx, r.Client, user)
}

// removePassword deletes the Secret the platform made for a user, found by its name so that the
// controller needs no right to list Secrets. Without a Cluster, the Secret goes with the user it
// is owned by.
func (r *SQLUserReconciler) removePassword(ctx context.Context, user *v1alpha1.SQLUser, cluster *cnpg.Cluster) error {
	if cluster == nil {
		return nil
	}
	password := &corev1.Secret{}
	key := client.ObjectKey{Namespace: user.Namespace, Name: userSecretName(cluster.Name, user.Spec.Name)}
	if err := r.APIReader.Get(ctx, key, password); err != nil {
		return client.IgnoreNotFound(err)
	}
	if !metav1.IsControlledBy(password, user) {
		return nil
	}
	return client.IgnoreNotFound(r.Client.Delete(ctx, password))
}
