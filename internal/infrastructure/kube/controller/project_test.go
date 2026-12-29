package controller_test

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
)

const (
	creator         = "creator@platform-system.iam.gserviceaccount.com"
	creatorUniqueID = "100000000000000000001"
	// federatedCreator is a person of the workforce pool people, whose UID pins the binding.
	federatedCreator = "principal://iam.googleapis.com/locations/global/workforcePools/people/subject/alice"
	peoplePoolUID    = "8f1c2a4e-0000-4000-8000-000000000001"
)

var ctx = context.Background()

func eventually(t *testing.T, what string, condition func() bool) {
	t.Helper()
	eventuallyWithin(t, 20*time.Second, what, condition)
}

// eventuallyWithin waits for a condition as long as given: what a reconciler only sees on its
// periodic resync takes up to that period.
func eventuallyWithin(t *testing.T, wait time.Duration, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func readyProject(t *testing.T, env *kubetest.Env, name string) *v1alpha1.Project {
	t.Helper()
	project := &v1alpha1.Project{}
	eventually(t, "project "+name+" to become ready", func() bool {
		err := env.Client.Get(ctx, client.ObjectKey{Name: name}, project)
		return err == nil && apimeta.IsStatusConditionTrue(project.Status.Conditions, v1alpha1.ConditionReady)
	})
	return project
}

func TestProjectReconciler(t *testing.T) {
	env := kubetest.Start(t)
	env.StartControllers(t, kubetest.Topology(false))

	// The gateway records the creator as a member; projects stored before federation hold a bare
	// email, as project-two does.
	for name, storedCreator := range map[string]string{"project-one": "serviceAccount:" + creator, "project-two": creator} {
		project := &v1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1alpha1.ProjectSpec{Creator: storedCreator, CreatorUniqueID: creatorUniqueID}}
		if err := env.Client.Create(ctx, project); err != nil {
			t.Fatal(err)
		}
	}
	federated := &v1alpha1.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "project-federated"},
		Spec:       v1alpha1.ProjectSpec{Creator: federatedCreator, CreatorUniqueID: peoplePoolUID},
	}
	if err := env.Client.Create(ctx, federated); err != nil {
		t.Fatal(err)
	}
	one, two := readyProject(t, env, "project-one"), readyProject(t, env, "project-two")
	readyProject(t, env, "project-federated")

	t.Run("federated creator is owner, pinned to its pool", func(t *testing.T) {
		policy := &v1alpha1.IAMPolicy{}
		if err := env.Client.Get(ctx, client.ObjectKey{Namespace: "cloud-project-federated", Name: v1alpha1.ProjectPolicyName}, policy); err != nil {
			t.Fatal(err)
		}
		if len(policy.Spec.Bindings) != 1 || policy.Spec.Bindings[0].Role != "roles/owner" ||
			len(policy.Spec.Bindings[0].Members) != 1 || policy.Spec.Bindings[0].Members[0] != federatedCreator ||
			policy.Spec.MemberIDs[federatedCreator] != peoplePoolUID || len(policy.Spec.MemberIDs) != 1 {
			t.Fatalf("policy of a project a federated person created %+v", policy.Spec)
		}
	})

	t.Run("no workload rights where no instance is served", func(t *testing.T) {
		bindings := &rbacv1.RoleBindingList{}
		if err := env.Client.List(ctx, bindings, client.InNamespace("cloud-project-one")); err != nil || len(bindings.Items) != 0 {
			t.Errorf("role bindings of a project without instances: %d, %v", len(bindings.Items), err)
		}
	})

	t.Run("number and namespace", func(t *testing.T) {
		if one.Status.ProjectNumber < 100_000_000_000 || one.Status.ProjectNumber == two.Status.ProjectNumber {
			t.Errorf("project numbers %d and %d", one.Status.ProjectNumber, two.Status.ProjectNumber)
		}
		namespace := &corev1.Namespace{}
		if err := env.Client.Get(ctx, client.ObjectKey{Name: "cloud-project-one"}, namespace); err != nil {
			t.Fatal(err)
		}
		if namespace.Labels[v1alpha1.ProjectIDLabel] != "project-one" || !metav1.IsControlledBy(namespace, one) {
			t.Errorf("namespace labels %v, owners %v", namespace.Labels, namespace.OwnerReferences)
		}
		if one.Status.Namespace != "cloud-project-one" {
			t.Errorf("status.namespace = %q", one.Status.Namespace)
		}
	})

	t.Run("creator stored as a bare email is owner", func(t *testing.T) {
		policy := &v1alpha1.IAMPolicy{}
		if err := env.Client.Get(ctx, client.ObjectKey{Namespace: "cloud-project-two", Name: v1alpha1.ProjectPolicyName}, policy); err != nil {
			t.Fatal(err)
		}
		if len(policy.Spec.Bindings) != 1 || len(policy.Spec.Bindings[0].Members) != 1 ||
			policy.Spec.Bindings[0].Members[0] != "serviceAccount:"+creator ||
			policy.Spec.MemberIDs["serviceAccount:"+creator] != creatorUniqueID {
			t.Fatalf("policy of a project stored before federation %+v", policy.Spec)
		}
	})

	t.Run("creator is owner and the policy is not overwritten", func(t *testing.T) {
		policy := &v1alpha1.IAMPolicy{}
		key := client.ObjectKey{Namespace: "cloud-project-one", Name: v1alpha1.ProjectPolicyName}
		if err := env.Client.Get(ctx, key, policy); err != nil {
			t.Fatal(err)
		}
		if len(policy.Spec.Bindings) != 1 || policy.Spec.Bindings[0].Role != "roles/owner" ||
			policy.Spec.Bindings[0].Members[0] != "serviceAccount:"+creator ||
			policy.Spec.MemberIDs["serviceAccount:"+creator] != creatorUniqueID {
			t.Fatalf("initial policy %+v", policy.Spec)
		}
		policy.Spec.Bindings = nil
		if err := env.Client.Update(ctx, policy); err != nil {
			t.Fatal(err)
		}
		// Removing the finalizer forces a reconcile whose completion is observable: the
		// finalizer comes back.
		one.Finalizers = nil
		if err := env.Client.Update(ctx, one); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the next reconcile", func() bool {
			err := env.Client.Get(ctx, client.ObjectKey{Name: "project-one"}, one)
			return err == nil && len(one.Finalizers) == 1
		})
		if err := env.Client.Get(ctx, key, policy); err != nil || len(policy.Spec.Bindings) != 0 {
			t.Errorf("reconcile restored the creator binding: %+v, %v", policy.Spec, err)
		}
	})

	t.Run("deletion removes the namespace", func(t *testing.T) {
		if err := env.Client.Delete(ctx, two); err != nil {
			t.Fatal(err)
		}
		namespace := &corev1.Namespace{}
		eventually(t, "the namespace to be deleted", func() bool {
			err := env.Client.Get(ctx, client.ObjectKey{Name: "cloud-project-two"}, namespace)
			return err == nil && !namespace.DeletionTimestamp.IsZero()
		})
		if err := env.Client.Get(ctx, client.ObjectKey{Name: "project-two"}, two); err != nil {
			t.Fatalf("project gone before its namespace: %v", err)
		}
		if err := env.FinalizeNamespace(ctx, "cloud-project-two"); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the project to disappear", func() bool {
			return apierrors.IsNotFound(env.Client.Get(ctx, client.ObjectKey{Name: "project-two"}, two))
		})
	})

	t.Run("a foreign namespace is never adopted", func(t *testing.T) {
		foreign := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "cloud-project-three"}}
		if err := env.Client.Create(ctx, foreign); err != nil {
			t.Fatal(err)
		}
		project := &v1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: "project-three"}}
		if err := env.Client.Create(ctx, project); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the project to be marked as failed", func() bool {
			if err := env.Client.Get(ctx, client.ObjectKey{Name: "project-three"}, project); err != nil {
				return false
			}
			ready := apimeta.FindStatusCondition(project.Status.Conditions, v1alpha1.ConditionReady)
			return ready != nil && ready.Status == metav1.ConditionFalse && ready.Reason == v1alpha1.ReasonNamespaceConflict
		})

		if err := env.Client.Delete(ctx, project); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the failed project to be deletable", func() bool {
			return apierrors.IsNotFound(env.Client.Get(ctx, client.ObjectKey{Name: "project-three"}, project))
		})
		if err := env.Client.Get(ctx, client.ObjectKey{Name: "cloud-project-three"}, foreign); err != nil || !foreign.DeletionTimestamp.IsZero() {
			t.Errorf("the foreign namespace was touched: %v, deletion %v", err, foreign.DeletionTimestamp)
		}
	})
}
