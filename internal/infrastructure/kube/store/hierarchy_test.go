package store_test

import (
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	appiam "github.com/ricofehr/cloud-in-k8s/internal/application/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
)

func TestHierarchyCustomResources(t *testing.T) {
	env := kubetest.Start(t)
	folder := func(name, parent string) *v1alpha1.Folder {
		return &v1alpha1.Folder{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec:       v1alpha1.FolderSpec{DisplayName: "Engineering", Parent: parent},
		}
	}
	if err := env.Client.Create(ctx, folder("100000000001", "organizations/0")); err != nil {
		t.Fatalf("a valid folder is refused: %v", err)
	}
	for name, object := range map[string]client.Object{
		"a folder with a non-numeric name":  folder("engineering", "organizations/0"),
		"a folder under a project":          folder("100000000002", "projects/demo-project"),
		"a folder with a malformed parent":  folder("100000000003", "folders/x"),
		"a project with a malformed parent": &v1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: "demo-project"}, Spec: v1alpha1.ProjectSpec{Parent: "organisations/1"}},
	} {
		if err := env.Client.Create(ctx, object); !apierrors.IsInvalid(err) {
			t.Errorf("%s: got %v, want it refused as invalid", name, err)
		}
	}
}

func TestFolderStores(t *testing.T) {
	env := kubetest.Start(t)
	policies := &store.Policies{Client: env.Client, PlatformNamespace: kubetest.PlatformNamespace}
	folders := &store.Folders{Client: env.Client, Policies: policies}
	organization := resourcemanager.OrganizationRef("0")

	parent, err := folders.Create(ctx, resourcemanager.Folder{DisplayName: "Engineering", Parent: organization})
	if err != nil || !resourcemanager.ValidNumericID(parent.ID) || len(parent.ID) != 12 || parent.State != resourcemanager.FolderActive ||
		parent.Parent != organization || parent.CreateTime.IsZero() || parent.Etag == "" {
		t.Fatalf("create: %+v, %v", parent, err)
	}
	child, err := folders.Create(ctx, resourcemanager.Folder{DisplayName: "Team", Parent: parent.Ref()})
	if err != nil || child.Parent != parent.Ref() {
		t.Fatalf("create a child: %+v, %v", child, err)
	}
	if got, err := folders.Get(ctx, child.ID); err != nil || got.DisplayName != "Team" || got.Parent != parent.Ref() {
		t.Errorf("get: %+v, %v", got, err)
	}
	for _, missing := range []string{"100000000000", "abc", "../x"} {
		_, err := folders.Get(ctx, missing)
		wantStatus(t, "get "+missing, err, apierror.NotFound)
	}
	if listed, err := folders.List(ctx); err != nil || len(listed) != 2 {
		t.Errorf("list: %+v, %v", listed, err)
	}

	moved := child
	moved.DisplayName, moved.Parent = "Platform", organization
	updated, err := folders.Update(ctx, moved)
	if err != nil || updated.DisplayName != "Platform" || updated.Parent != organization || updated.Etag == child.Etag {
		t.Errorf("update: %+v, %v", updated, err)
	}
	_, err = folders.Update(ctx, moved)
	wantStatus(t, "update with a stale etag", err, apierror.Aborted)

	policy, err := policies.GetFolder(ctx, child.ID)
	if err != nil || len(policy.Bindings) != 0 || policy.Etag == "" {
		t.Fatalf("the new folder's policy: %+v, %v", policy, err)
	}
	account := iam.ServiceAccountMember("viewer@demo-project.iam.gserviceaccount.com")
	written, err := policies.SetFolder(ctx, child.ID, iam.Policy{
		Etag: policy.Etag, Bindings: []iam.Binding{{Role: "roles/viewer", Members: []string{account}}},
		MemberIDs: map[string]string{account: "100000000000000000001"},
	})
	if err != nil || len(written.Bindings) != 1 {
		t.Fatalf("set the folder policy: %+v, %v", written, err)
	}
	_, err = policies.SetFolder(ctx, child.ID, iam.Policy{Etag: policy.Etag})
	wantStatus(t, "set the folder policy with a stale etag", err, apierror.Aborted)
	all, err := policies.ListFolders(ctx)
	if err != nil || len(all) != 2 || len(all[child.ID].Bindings) != 1 || len(all[parent.ID].Bindings) != 0 {
		t.Errorf("list folder policies: %+v, %v", all, err)
	}
	object := &v1alpha1.IAMPolicy{}
	if err := env.Client.Get(ctx, client.ObjectKey{Namespace: kubetest.PlatformNamespace, Name: "folder-" + child.ID}, object); err != nil ||
		len(object.OwnerReferences) != 1 || object.OwnerReferences[0].Name != child.ID {
		t.Errorf("the folder policy is not owned by its folder: %+v, %v", object.OwnerReferences, err)
	}

	if err := folders.Delete(ctx, child.ID); err != nil {
		t.Fatal(err)
	}
	_, err = folders.Get(ctx, child.ID)
	wantStatus(t, "get a deleted folder", err, apierror.NotFound)
	_, err = policies.GetFolder(ctx, child.ID)
	wantStatus(t, "the policy of a deleted folder", err, apierror.NotFound)
	wantStatus(t, "delete a deleted folder", folders.Delete(ctx, child.ID), apierror.NotFound)

	projects := &store.Projects{Client: env.Client}
	if _, err := projects.Create(ctx, resourcemanager.Project{ID: "legacy-project"}); err != nil {
		t.Fatal(err)
	}
	legacy, err := projects.Get(ctx, "legacy-project")
	if err != nil || !legacy.Parent.IsZero() {
		t.Errorf("a project stored without a parent: %+v, %v", legacy.Parent, err)
	}
	if _, err := projects.Create(ctx, resourcemanager.Project{ID: "nested-project", Parent: parent.Ref()}); err != nil {
		t.Fatal(err)
	}
	nested, _ := projects.Get(ctx, "nested-project")
	nested.Parent = resourcemanager.Ref{}
	if updated, err := projects.Update(ctx, nested); err != nil || !updated.Parent.IsZero() {
		t.Errorf("move a project back under the organization: %+v, %v", updated.Parent, err)
	}
}

func TestOrganizationPolicyDeclaredAdministrators(t *testing.T) {
	env := kubetest.Start(t)
	policies := &store.Policies{Client: env.Client, PlatformNamespace: kubetest.PlatformNamespace}
	if declared, err := policies.GetDeclared(ctx); err != nil || declared.Recorded || len(declared.Policy.Bindings) != 0 {
		t.Errorf("no organization policy yet: %+v, %v", declared, err)
	}
	admin := iam.ServiceAccountMember("admin@platform-system.iam.gserviceaccount.com")
	adminPolicy := iam.Policy{Bindings: []iam.Binding{{Role: "roles/owner", Members: []string{admin}}}, MemberIDs: map[string]string{admin: "1"}}
	if err := policies.EnsureAdmin(ctx, adminPolicy); err != nil {
		t.Fatal(err)
	}
	upgraded, err := policies.GetDeclared(ctx)
	if err != nil || upgraded.Recorded || len(upgraded.Policy.Bindings) != 1 {
		t.Fatalf("a policy without the annotation: %+v, %v", upgraded, err)
	}
	members := []string{iam.WorkforceGroupMember("people", "admins")}
	written, err := policies.SetDeclared(ctx, appiam.DeclaredPolicy{Policy: upgraded.Policy, Declared: members, Recorded: true})
	if err != nil {
		t.Fatal(err)
	}
	recorded, err := policies.GetDeclared(ctx)
	if err != nil || !recorded.Recorded || !slices.Equal(recorded.Declared, members) || recorded.Policy.Etag != written.Etag {
		t.Errorf("recorded: %+v, %v", recorded, err)
	}
	_, err = policies.SetDeclared(ctx, appiam.DeclaredPolicy{Policy: upgraded.Policy, Recorded: true})
	wantStatus(t, "declare with a stale etag", err, apierror.Aborted)
	if _, err := policies.SetOrganization(ctx, recorded.Policy); err != nil {
		t.Fatal(err)
	}
	if kept, _ := policies.GetDeclared(ctx); !kept.Recorded || !slices.Equal(kept.Declared, members) {
		t.Errorf("a write through the API dropped the declared administrators: %+v", kept)
	}
}

func TestHierarchyLock(t *testing.T) {
	env := kubetest.Start(t)
	lock := func(holder string, now func() time.Time) *store.HierarchyLock {
		return &store.HierarchyLock{
			Client: env.Client, Namespace: kubetest.PlatformNamespace, Holder: holder,
			Duration: store.DefaultLeaseDuration, Wait: 2 * time.Second, Now: now,
		}
	}

	t.Run("acquirers serialize", func(t *testing.T) {
		var inside, overlaps atomic.Int32
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				unlock, err := lock("gateway", time.Now).Lock(ctx)
				if err != nil {
					t.Error(err)
					return
				}
				if inside.Add(1) > 1 {
					overlaps.Add(1)
				}
				time.Sleep(20 * time.Millisecond)
				inside.Add(-1)
				unlock()
			})
		}
		wg.Wait()
		if overlaps.Load() > 0 {
			t.Errorf("%d acquirers held the lock together", overlaps.Load())
		}
	})

	t.Run("a held lock times out", func(t *testing.T) {
		unlock, err := lock("first", time.Now).Lock(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer unlock()
		short := lock("second", time.Now)
		short.Wait = 300 * time.Millisecond
		_, err = short.Lock(ctx)
		wantStatus(t, "waiting on a held lock", err, apierror.Aborted)
	})

	t.Run("an expired holder is taken over and its release keeps the new holder", func(t *testing.T) {
		staleUnlock, err := lock("dead", time.Now).Lock(ctx)
		if err != nil {
			t.Fatal(err)
		}
		later := func() time.Time { return time.Now().Add(time.Minute) }
		unlock, err := lock("alive", later).Lock(ctx)
		if err != nil {
			t.Fatalf("an expired lock was not taken over: %v", err)
		}
		staleUnlock()
		lease := &coordinationv1.Lease{}
		if err := env.Client.Get(ctx, client.ObjectKey{Namespace: kubetest.PlatformNamespace, Name: "hierarchy"}, lease); err != nil ||
			lease.Spec.HolderIdentity == nil || len(*lease.Spec.HolderIdentity) < len("alive") || (*lease.Spec.HolderIdentity)[:5] != "alive" {
			t.Errorf("the stale holder's release dropped the new holder's lease: %+v, %v", lease.Spec.HolderIdentity, err)
		}
		unlock()
		if err := env.Client.Get(ctx, client.ObjectKeyFromObject(lease), &coordinationv1.Lease{}); !apierrors.IsNotFound(err) {
			t.Errorf("the lease is still there after its release: %v", err)
		}
	})
}
