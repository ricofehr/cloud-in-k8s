package store_test

import (
	"context"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
)

const projectID = "demo-project"

var ctx = context.Background()

func wantStatus(t *testing.T, name string, err error, status apierror.Status) {
	t.Helper()
	if !apierror.Is(err, status) {
		t.Errorf("%s: got %v, want %s", name, err, status)
	}
}

func TestStores(t *testing.T) {
	env := kubetest.Start(t)
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: v1alpha1.ProjectNamespace(projectID)}}
	if err := env.Client.Create(ctx, namespace); err != nil {
		t.Fatal(err)
	}

	t.Run("projects", func(t *testing.T) {
		projects := &store.Projects{Client: env.Client}
		created, err := projects.Create(ctx, resourcemanager.Project{
			ID: projectID, DisplayName: "Demo", Labels: map[string]string{"env": "dev"},
			Creator: "creator@x.iam.gserviceaccount.com", CreatorUniqueID: "100000000000000000001",
		})
		if err != nil || created.UID == "" || created.State != resourcemanager.StateUnspecified {
			t.Fatalf("create: %+v, %v", created, err)
		}
		_, err = projects.Create(ctx, resourcemanager.Project{ID: projectID})
		wantStatus(t, "duplicate", err, apierror.AlreadyExists)
		_, err = projects.Create(ctx, resourcemanager.Project{ID: "Bad_Id"})
		wantStatus(t, "id refused by the API server", err, apierror.InvalidArgument)

		got, err := projects.Get(ctx, projectID)
		if err != nil || got.DisplayName != "Demo" || got.Labels["env"] != "dev" || got.Creator == "" ||
			got.CreatorUniqueID != "100000000000000000001" || got.CreateTime.IsZero() {
			t.Errorf("get: %+v, %v", got, err)
		}
		for _, missing := range []string{"ghost-project", "..", "a/b", "a%25b", "UPPER"} {
			_, err = projects.Get(ctx, missing)
			wantStatus(t, "get "+missing, err, apierror.NotFound)
		}

		got.DisplayName, got.Labels = "Renamed", map[string]string{"tier": "test"}
		updated, err := projects.Update(ctx, got)
		if err != nil || updated.DisplayName != "Renamed" || updated.Labels["tier"] != "test" || updated.UID != created.UID {
			t.Errorf("update: %+v, %v", updated, err)
		}
		list, err := projects.List(ctx)
		if err != nil || len(list) != 1 {
			t.Errorf("list: %+v, %v", list, err)
		}
		object := &v1alpha1.Project{}
		if err := env.Client.Get(ctx, client.ObjectKey{Name: projectID}, object); err != nil {
			t.Fatal(err)
		}
		object.Status.ProjectNumber = 424242
		if err := env.Client.Status().Update(ctx, object); err != nil {
			t.Fatal(err)
		}
		if byNumber, err := projects.ByNumber(ctx, 424242); err != nil || byNumber.ID != projectID {
			t.Errorf("by number: %+v, %v", byNumber, err)
		}
		_, err = projects.ByNumber(ctx, 7)
		wantStatus(t, "unknown number", err, apierror.NotFound)
		if err := projects.Delete(ctx, projectID); err != nil {
			t.Fatal(err)
		}
		wantStatus(t, "delete missing", projects.Delete(ctx, projectID), apierror.NotFound)
		_, err = projects.ByNumber(ctx, 424242)
		wantStatus(t, "number of a deleted project", err, apierror.NotFound)
	})

	t.Run("service accounts", func(t *testing.T) {
		accounts := &store.Accounts{Client: env.Client}
		account := iam.ServiceAccount{ProjectID: projectID, AccountID: "builder", DisplayName: "Builder", UniqueID: "123456789012345678901"}
		if _, err := accounts.Create(ctx, account); err != nil {
			t.Fatal(err)
		}
		_, err := accounts.Create(ctx, account)
		wantStatus(t, "duplicate", err, apierror.AlreadyExists)
		_, err = accounts.Create(ctx, iam.ServiceAccount{ProjectID: "ghost-project", AccountID: "builder", UniqueID: account.UniqueID})
		wantStatus(t, "create in a missing project", err, apierror.NotFound)

		got, err := accounts.Get(ctx, projectID, "builder")
		if err != nil || got != account {
			t.Errorf("get: %+v, %v", got, err)
		}
		_, err = accounts.Update(ctx, projectID, "builder", func(stored *iam.ServiceAccount) error {
			stored.Disabled, stored.Description = true, "builds things"
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if reread, _ := accounts.Get(ctx, projectID, "builder"); !reread.Disabled || reread.Description != "builds things" {
			t.Errorf("update not stored: %+v", reread)
		}

		// A write that lands between the read and the write of an update must not be overwritten.
		_, err = accounts.Update(ctx, projectID, "builder", func(stored *iam.ServiceAccount) error {
			stored.DisplayName = "renamed"
			_, concurrent := accounts.Update(ctx, projectID, "builder", func(inner *iam.ServiceAccount) error {
				inner.Disabled = false
				return nil
			})
			return concurrent
		})
		wantStatus(t, "update racing with another write", err, apierror.Aborted)
		if reread, _ := accounts.Get(ctx, projectID, "builder"); reread.Disabled || reread.DisplayName != "Builder" {
			t.Errorf("the concurrent write was lost or the stale one applied: %+v", reread)
		}
		for _, bad := range []string{"..", "a/b"} {
			_, err = accounts.Get(ctx, projectID, bad)
			wantStatus(t, "get account "+bad, err, apierror.NotFound)
			_, err = accounts.Get(ctx, bad, "builder")
			wantStatus(t, "get in project "+bad, err, apierror.NotFound)
		}
		list, err := accounts.List(ctx, projectID)
		if err != nil || len(list) != 1 {
			t.Errorf("list: %+v, %v", list, err)
		}
		if empty, err := accounts.List(ctx, "ghost-project"); err != nil || len(empty) != 0 {
			t.Errorf("list of a missing project: %+v, %v", empty, err)
		}
		if err := accounts.Delete(ctx, projectID, "builder"); err != nil {
			t.Fatal(err)
		}
		_, err = accounts.Get(ctx, projectID, "builder")
		wantStatus(t, "get deleted", err, apierror.NotFound)
		wantStatus(t, "delete missing", accounts.Delete(ctx, projectID, "builder"), apierror.NotFound)
	})

	t.Run("keys", func(t *testing.T) {
		keys := &store.Keys{Client: env.Client}
		accounts := &store.Accounts{Client: env.Client}
		owner := iam.ServiceAccount{ProjectID: projectID, AccountID: "builder", UniqueID: "123456789012345678902"}
		if _, err := accounts.Create(ctx, owner); err != nil {
			t.Fatal(err)
		}
		validAfter := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		key := iam.Key{
			ProjectID: projectID, AccountID: "builder", AccountUniqueID: owner.UniqueID,
			ID:             "0123456789abcdef0123456789abcdef01234567",
			CertificatePEM: []byte("CERTIFICATE"), ValidAfter: validAfter, ValidBefore: validAfter.AddDate(10, 0, 0),
		}
		if _, err := keys.Create(ctx, key); err != nil {
			t.Fatal(err)
		}
		_, err := keys.Create(ctx, key)
		wantStatus(t, "duplicate", err, apierror.AlreadyExists)

		orphan := key
		orphan.ID, orphan.AccountID = "1123456789abcdef0123456789abcdef01234567", "deleted-account"
		_, err = keys.Create(ctx, orphan)
		wantStatus(t, "key for an account that is gone", err, apierror.NotFound)
		stale := key
		stale.ID, stale.AccountUniqueID = "2123456789abcdef0123456789abcdef01234567", "123456789012345678999"
		_, err = keys.Create(ctx, stale)
		wantStatus(t, "key for an earlier account of the same name", err, apierror.NotFound)

		stored := &v1alpha1.IAMServiceAccountKey{}
		if err := env.Client.Get(ctx, client.ObjectKey{Namespace: v1alpha1.ProjectNamespace(projectID), Name: key.ID}, stored); err != nil {
			t.Fatal(err)
		}
		if len(stored.OwnerReferences) != 1 || stored.OwnerReferences[0].Kind != "IAMServiceAccount" || stored.OwnerReferences[0].Name != "builder" {
			t.Errorf("key is not owned by its account: %+v", stored.OwnerReferences)
		}
		_, err = keys.Get(ctx, projectID, "builder", "..")
		wantStatus(t, "key id that cannot name an object", err, apierror.NotFound)

		got, err := keys.Get(ctx, projectID, "builder", key.ID)
		if err != nil || got.AccountUniqueID != owner.UniqueID || string(got.CertificatePEM) != "CERTIFICATE" || !got.ValidAfter.Equal(validAfter) || !got.ValidBefore.Equal(key.ValidBefore) {
			t.Errorf("get: %+v, %v", got, err)
		}
		_, err = keys.Get(ctx, projectID, "another", key.ID)
		wantStatus(t, "key read through another account", err, apierror.NotFound)
		wantStatus(t, "key deleted through another account", keys.Delete(ctx, projectID, "another", key.ID), apierror.NotFound)

		if list, err := keys.List(ctx, projectID, "builder"); err != nil || len(list) != 1 {
			t.Errorf("list: %+v, %v", list, err)
		}
		if list, err := keys.List(ctx, projectID, "another"); err != nil || len(list) != 0 {
			t.Errorf("list of another account: %+v, %v", list, err)
		}
		if err := keys.Delete(ctx, projectID, "builder", key.ID); err != nil {
			t.Fatal(err)
		}
		_, err = keys.Get(ctx, projectID, "builder", key.ID)
		wantStatus(t, "get deleted", err, apierror.NotFound)
	})

	t.Run("policies", func(t *testing.T) {
		policies := &store.Policies{Client: env.Client, PlatformNamespace: kubetest.PlatformNamespace}
		_, err := policies.Get(ctx, projectID)
		wantStatus(t, "get before creation", err, apierror.NotFound)
		_, err = policies.Set(ctx, projectID, iam.Policy{})
		wantStatus(t, "set before creation", err, apierror.NotFound)

		object := &v1alpha1.IAMPolicy{ObjectMeta: metav1.ObjectMeta{
			Namespace: v1alpha1.ProjectNamespace(projectID), Name: v1alpha1.ProjectPolicyName,
		}}
		if err := env.Client.Create(ctx, object); err != nil {
			t.Fatal(err)
		}
		first, err := policies.Get(ctx, projectID)
		if err != nil || first.Etag == "" || len(first.Bindings) != 0 {
			t.Fatalf("get: %+v, %v", first, err)
		}
		granted := iam.Grant(iam.Identity{Email: "a@x.iam.gserviceaccount.com", UniqueID: "100000000000000000001"}, "roles/viewer")
		granted.Etag = first.Etag
		second, err := policies.Set(ctx, projectID, granted)
		if err != nil || second.Etag == first.Etag || len(second.Bindings) != 1 ||
			second.MemberIDs["serviceAccount:a@x.iam.gserviceaccount.com"] != "100000000000000000001" {
			t.Fatalf("set: %+v, %v", second, err)
		}
		_, err = policies.Set(ctx, projectID, iam.Policy{Etag: first.Etag})
		wantStatus(t, "stale etag", err, apierror.Aborted)
		if current, _ := policies.Get(ctx, projectID); current.Etag != second.Etag || len(current.Bindings) != 1 {
			t.Errorf("a refused write changed the policy: %+v", current)
		}
		if _, err := policies.Set(ctx, projectID, iam.Policy{}); err != nil {
			t.Errorf("write without etag refused: %v", err)
		}

		if admin, err := policies.GetOrganization(ctx); err != nil || len(admin.Bindings) != 0 {
			t.Errorf("admin policy before bootstrap: %+v, %v", admin, err)
		}
		adminPolicy := iam.Grant(iam.Identity{Email: "admin@x.iam.gserviceaccount.com", UniqueID: "100000000000000000002"}, "roles/owner")
		if err := policies.EnsureAdmin(ctx, adminPolicy); err != nil {
			t.Fatal(err)
		}
		if err := policies.EnsureAdmin(ctx, iam.Policy{}); err != nil {
			t.Fatal(err)
		}
		if admin, err := policies.GetOrganization(ctx); err != nil || len(admin.Bindings) != 1 {
			t.Errorf("second EnsureAdmin overwrote the policy: %+v, %v", admin, err)
		}
	})

	t.Run("administrator policy", func(t *testing.T) {
		policies := &store.Policies{Client: env.Client, PlatformNamespace: kubetest.PlatformNamespace}
		admin, err := policies.GetOrganization(ctx)
		if err != nil {
			t.Fatal(err)
		}
		admins := iam.WorkforceGroupMember("people", "admins")
		changed := admin
		changed.Bindings = append(changed.Bindings, iam.Binding{Role: "roles/owner", Members: []string{admins}})
		changed.MemberIDs = map[string]string{admins: "pool-uid"}
		written, err := policies.SetOrganization(ctx, changed)
		if err != nil || written.Etag == admin.Etag || len(written.Bindings) != 2 || written.MemberIDs[admins] != "pool-uid" {
			t.Fatalf("set the administrator policy: %+v, %v", written, err)
		}
		_, err = policies.SetOrganization(ctx, iam.Policy{Etag: admin.Etag})
		wantStatus(t, "stale etag", err, apierror.Aborted)

		object := &v1alpha1.IAMPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: kubetest.PlatformNamespace, Name: v1alpha1.PlatformPolicyName}}
		if err := env.Client.Delete(ctx, object); err != nil {
			t.Fatal(err)
		}
		_, err = policies.SetOrganization(ctx, iam.Policy{Etag: written.Etag})
		wantStatus(t, "etag of a policy that is gone", err, apierror.Aborted)
		created, err := policies.SetOrganization(ctx, iam.Policy{Bindings: written.Bindings, MemberIDs: written.MemberIDs})
		if err != nil || created.Etag == "" || len(created.Bindings) != 2 {
			t.Errorf("create the administrator policy: %+v, %v", created, err)
		}
	})
}

func TestOutageIsReportedWithoutDetail(t *testing.T) {
	unreachable, err := client.New(&rest.Config{Host: "127.0.0.1:1", Timeout: time.Second}, client.Options{Scheme: kube.NewScheme()})
	if err != nil {
		t.Fatal(err)
	}
	_, err = (&store.Projects{Client: unreachable}).Get(ctx, projectID)
	wantStatus(t, "get during an outage", err, apierror.Unavailable)
	if message := apierror.From(err).Message; strings.Contains(message, "127.0.0.1") || strings.Contains(message, "dial") {
		t.Errorf("the client-visible message leaks the cause: %q", message)
	}
	if apierror.From(err).Cause == nil {
		t.Error("the cause is not kept for the logs")
	}
}
