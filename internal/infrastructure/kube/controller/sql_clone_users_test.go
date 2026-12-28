package controller_test

import (
	"slices"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/controller"
)

func TestInheritUsersTombstonesTheUsersASourceIsDeleting(t *testing.T) {
	t.Parallel()
	source := &v1alpha1.SQLInstance{ObjectMeta: metav1.ObjectMeta{Namespace: "cloud-p", Name: "source", UID: "source-uid"}}
	clone := &v1alpha1.SQLInstance{ObjectMeta: metav1.ObjectMeta{Namespace: "cloud-p", Name: "clone", UID: "clone-uid"}}
	userOf := func(owner *v1alpha1.SQLInstance, name string, deleting bool) *v1alpha1.SQLUser {
		user := &v1alpha1.SQLUser{
			ObjectMeta: metav1.ObjectMeta{Namespace: "cloud-p", Name: owner.Name + "." + name, OwnerReferences: ownerOf(owner)},
			Spec:       v1alpha1.SQLUserSpec{Instance: owner.Name, Name: name, Type: sql.UserTypeBuiltIn},
		}
		if deleting {
			user.DeletionTimestamp = &metav1.Time{Time: time.Now()}
			user.Finalizers = []string{"cloudk8s.dev/compute"}
		}
		return user
	}
	kept, going := userOf(source, "Kept", false), userOf(source, "Going", true)
	kubeClient := fake.NewClientBuilder().WithScheme(kube.NewScheme()).WithObjects(kept, going).Build()

	source.Status.DeletedUsers = []string{"Earlier"}
	if err := controller.InheritUsers(ctx, kubeClient, clone, source); err != nil {
		t.Fatal(err)
	}
	if want := []string{"Earlier", "Going"}; !slices.Equal(clone.Status.DeletedUsers, want) {
		t.Errorf("the clone remembers %v as deleted, want %v", clone.Status.DeletedUsers, want)
	}
	users := &v1alpha1.SQLUserList{}
	if err := kubeClient.List(ctx, users); err != nil {
		t.Fatal(err)
	}
	var cloned []string
	for i := range users.Items {
		if users.Items[i].Spec.Instance == clone.Name {
			cloned = append(cloned, users.Items[i].Spec.Name)
		}
	}
	if !slices.Equal(cloned, []string{"Kept"}) {
		t.Errorf("the clone's users = %v, want [Kept]", cloned)
	}
}
