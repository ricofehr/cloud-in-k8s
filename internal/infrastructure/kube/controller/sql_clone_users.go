package controller

import (
	"context"
	"slices"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
)

// inheritUsers gives a clone the users of its source: the data it recovers holds their roles, and
// the clone would otherwise carry logins that its list of users does not show. They are made as
// the API makes users, owned by the clone, with the source's password verifiers. The clone also
// remembers the names the source deleted, which a recovery brings back, and those it is deleting, which
// its finalizer has yet to record. It does nothing twice.
func (r *SQLInstanceReconciler) inheritUsers(ctx context.Context, clone, source *v1alpha1.SQLInstance) error {
	users := &v1alpha1.SQLUserList{}
	if err := r.Client.List(ctx, users, client.InNamespace(clone.Namespace)); err != nil {
		return err
	}
	held, inherited := map[string]bool{}, map[string]*v1alpha1.SQLUser{}
	var going []string
	for i := range users.Items {
		user := &users.Items[i]
		switch {
		case ownedBy(user, clone):
			held[user.Spec.Name] = true
		case ownedBy(user, source) && user.DeletionTimestamp.IsZero():
			inherited[user.Spec.Name] = user
		case ownedBy(user, source):
			going = append(going, user.Spec.Name)
		}
	}
	project, _ := v1alpha1.ProjectOfNamespace(clone.Namespace)
	for name, user := range inherited {
		if held[name] {
			continue
		}
		_, err := store.NewSQLUsers(r.Client).Create(ctx, sql.User{
			Meta:     compute.Meta{ProjectID: project, Name: name},
			Instance: clone.Name, InstanceUID: string(clone.UID),
			Type: user.Spec.Type, PasswordVerifier: user.Spec.PasswordVerifier,
		})
		if err != nil && !apierror.Is(err, apierror.AlreadyExists) {
			return err
		}
	}
	deleted := slices.Clone(clone.Status.DeletedUsers)
	for _, name := range append(slices.Clone(source.Status.DeletedUsers), going...) {
		if !slices.Contains(deleted, name) {
			deleted = append(deleted, name)
		}
	}
	clone.Status.DeletedUsers = capDeletedUsers(slices.DeleteFunc(deleted, func(name string) bool { return inherited[name] != nil }))
	return nil
}
