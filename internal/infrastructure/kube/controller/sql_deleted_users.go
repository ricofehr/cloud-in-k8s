package controller

import (
	"context"
	"slices"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cnpg"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

// maxDeletedUsers is how many deleted names an instance remembers, as many as its schema allows:
// past it the oldest are forgotten.
const maxDeletedUsers = 1000

// recordDeletedUser remembers on its instance that a user was deleted, so that the role it had
// stays declared absent: data recovered from a backup taken before the deletion holds the role
// again, which CloudNativePG leaves alone unless it is told to drop it. An instance that is gone
// or going remembers nothing.
func recordDeletedUser(ctx context.Context, kubeClient client.Client, user *v1alpha1.SQLUser) error {
	instance, err := liveInstanceOf(ctx, kubeClient, user, user.Spec.Instance)
	if err != nil || instance == nil || slices.Contains(instance.Status.DeletedUsers, user.Spec.Name) {
		return err
	}
	instance.Status.DeletedUsers = capDeletedUsers(append(slices.Clone(instance.Status.DeletedUsers), user.Spec.Name))
	return kubeClient.Status().Update(ctx, instance)
}

// capDeletedUsers keeps the newest names that fit.
func capDeletedUsers(names []string) []string {
	return names[max(0, len(names)-maxDeletedUsers):]
}

// deletedUserRoles settles the names an instance remembers as deleted against its users: a name
// that a live user bears is forgotten, being created again, and each of the others that no user
// holds a role for is declared absent. Names are compared as PostgreSQL does, exactly.
func deletedUserRoles(instance *v1alpha1.SQLInstance, users []v1alpha1.SQLUser) []cnpg.RoleConfiguration {
	live, named := map[string]bool{}, map[string]bool{}
	for i := range users {
		named[users[i].Spec.Name] = true
		if users[i].DeletionTimestamp.IsZero() {
			live[users[i].Spec.Name] = true
		}
	}
	instance.Status.DeletedUsers = slices.DeleteFunc(slices.Clone(instance.Status.DeletedUsers), func(name string) bool { return live[name] })
	var roles []cnpg.RoleConfiguration
	for _, name := range instance.Status.DeletedUsers {
		if !named[name] {
			roles = append(roles, cnpg.RoleConfiguration{Name: name, Ensure: cnpg.EnsureAbsent, ConnectionLimit: noConnectionLimit})
		}
	}
	return roles
}
