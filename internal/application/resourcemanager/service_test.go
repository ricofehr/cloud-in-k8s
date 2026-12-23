package resourcemanager_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/application/apptest"
	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/application/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/application/resourcemanager"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domainiam "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/operation"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
)

var (
	creator  = auth.Principal{Email: "creator@platform-system.iam.gserviceaccount.com", UniqueID: "100000000000000000001"}
	stranger = auth.Principal{Email: "stranger@platform-system.iam.gserviceaccount.com", UniqueID: "100000000000000000002"}
	admin    = auth.Principal{Email: "platform-admin@platform-system.iam.gserviceaccount.com", UniqueID: "100000000000000000003"}
	ctx      = context.Background()
)

func newService() (*resourcemanager.Service, *apptest.Memory) {
	memory := apptest.NewMemory()
	policy := domainiam.Grant(creator.Identity(), "roles/resourcemanager.projectCreator")
	owner := domainiam.Grant(admin.Identity(), "roles/owner")
	policy.Bindings = append(policy.Bindings, owner.Bindings...)
	policy.MemberIDs[domainiam.ServiceAccountMember(admin.Email)] = admin.UniqueID
	memory.SetAdminPolicy(policy)
	return &resourcemanager.Service{
		Projects: memory.Projects, Lock: memory.Lock, Authorizer: &iam.Authorizer{Policies: memory.Policies, Hierarchy: memory.Hierarchy},
		ReservedIDs: []string{"reserved-id"}, ProtectedIDs: []string{"platform-system"},
	}, memory
}

func wantStatus(t *testing.T, name string, err error, status apierror.Status) {
	t.Helper()
	if !apierror.Is(err, status) {
		t.Errorf("%s: got %v, want %s", name, err, status)
	}
}

func createActive(t *testing.T, service *resourcemanager.Service, memory *apptest.Memory, projectID string) operation.Ref {
	t.Helper()
	ref, err := service.CreateProject(ctx, creator, domain.Project{ID: projectID, DisplayName: "Demo"})
	if err != nil {
		t.Fatal(err)
	}
	memory.Activate(projectID)
	return ref
}

func TestCreateProjectAndOperation(t *testing.T) {
	service, memory := newService()
	ref, err := service.CreateProject(ctx, creator, domain.Project{ID: "demo-project", DisplayName: "Demo"})
	if err != nil {
		t.Fatal(err)
	}

	pending, err := service.GetOperation(ctx, creator, ref.Encode())
	if err != nil || pending.State.Done || pending.Project != nil {
		t.Fatalf("pending operation: %+v, %v", pending, err)
	}
	_, err = service.GetOperation(ctx, stranger, ref.Encode())
	wantStatus(t, "operation polled by a stranger", err, apierror.PermissionDenied)

	memory.Activate("demo-project")
	done, err := service.GetOperation(ctx, creator, ref.Encode())
	if err != nil || !done.State.Done || done.Project == nil || done.Project.State != domain.StateActive || done.Project.Number == 0 {
		t.Fatalf("finished operation: %+v, %v", done, err)
	}

	if _, err := service.GetProject(ctx, creator, "demo-project"); err != nil {
		t.Errorf("the creator cannot read the project it created: %v", err)
	}
}

// TestFederatedCreator covers "Federated caller creates a project" and "Polling the creation":
// a person of a workforce pool holding the creation permission through a group creates a
// project, polls its creation and owns it, pinned to its pool.
func TestFederatedCreator(t *testing.T) {
	service, memory := newService()
	const poolUID = "8f1c2a4e-0000-4000-8000-000000000001"
	alice := auth.Principal{Kind: domainiam.WorkforceIdentity, UniqueID: poolUID, Pool: "people", Subject: "alice", Groups: []string{"admins"}}
	sameSubjectElsewhere := alice
	sameSubjectElsewhere.UniqueID, sameSubjectElsewhere.Groups = "8f1c2a4e-0000-4000-8000-000000000099", nil
	admins := domainiam.WorkforceGroupMember("people", "admins")
	policy, _ := memory.Policies.GetOrganization(ctx)
	policy.Bindings = append(policy.Bindings, domainiam.Binding{Role: "roles/resourcemanager.projectCreator", Members: []string{admins}})
	policy.MemberIDs[admins] = poolUID
	memory.SetAdminPolicy(policy)

	ref, err := service.CreateProject(ctx, alice, domain.Project{ID: "alice-project"})
	if err != nil {
		t.Fatal(err)
	}
	stored, _ := memory.Projects.Get(ctx, "alice-project")
	if stored.Creator != domainiam.WorkforceSubjectMember("people", "alice") || stored.CreatorUniqueID != poolUID {
		t.Errorf("stored creator: %q %q", stored.Creator, stored.CreatorUniqueID)
	}
	pending, err := service.GetOperation(ctx, alice, ref.Encode())
	if err != nil || pending.State.Done {
		t.Fatalf("the federated creator polls the creation: %+v, %v", pending, err)
	}
	_, err = service.GetOperation(ctx, sameSubjectElsewhere, ref.Encode())
	wantStatus(t, "polled by the same subject of a pool created again", err, apierror.PermissionDenied)

	memory.Activate("alice-project")
	done, err := service.GetOperation(ctx, alice, ref.Encode())
	if err != nil || !done.State.Done || done.Project == nil {
		t.Fatalf("finished operation: %+v, %v", done, err)
	}
	owned, _ := memory.Policies.Get(ctx, "alice-project")
	member := domainiam.WorkforceSubjectMember("people", "alice")
	if len(owned.Bindings) != 1 || owned.Bindings[0].Role != "roles/owner" || owned.Bindings[0].Members[0] != member || owned.MemberIDs[member] != poolUID {
		t.Errorf("policy of the project: %+v", owned)
	}
	projects, err := service.ListProjects(ctx, alice)
	if err != nil || len(projects) != 1 || projects[0].ID != "alice-project" {
		t.Errorf("the federated creator lists %+v, %v", projects, err)
	}
}

func TestCreatorIsStoredAsItsMember(t *testing.T) {
	service, memory := newService()
	if _, err := service.CreateProject(ctx, creator, domain.Project{ID: "demo-project"}); err != nil {
		t.Fatal(err)
	}
	stored, err := memory.Projects.Get(ctx, "demo-project")
	if err != nil || stored.Creator != "serviceAccount:"+creator.Email || stored.CreatorUniqueID != creator.UniqueID {
		t.Errorf("stored creator: %q %q, %v", stored.Creator, stored.CreatorUniqueID, err)
	}
}

// TestProjectStoredBeforeFederation polls the creation of a project whose creator was stored as
// a bare email, as before federation.
func TestProjectStoredBeforeFederation(t *testing.T) {
	service, memory := newService()
	created, err := memory.Projects.Create(ctx, domain.Project{ID: "demo-project", Creator: creator.Email, CreatorUniqueID: creator.UniqueID})
	if err != nil {
		t.Fatal(err)
	}
	ref := operation.Ref{Verb: operation.VerbCreate, Kind: resourcemanager.ProjectKind, Name: created.ID, UID: created.UID}
	if _, err := service.GetOperation(ctx, creator, ref.Encode()); err != nil {
		t.Errorf("the creator of a project stored before federation cannot poll its creation: %v", err)
	}
	_, err = service.GetOperation(ctx, stranger, ref.Encode())
	wantStatus(t, "polled by a stranger", err, apierror.PermissionDenied)
	memory.Activate("demo-project")
	if _, err := service.GetProject(ctx, creator, "demo-project"); err != nil {
		t.Errorf("the creator of a project stored before federation does not own it: %v", err)
	}
}

func TestCreatorShortcutEndsWithCreation(t *testing.T) {
	service, memory := newService()
	ref := createActive(t, service, memory, "demo-project")
	if _, err := memory.Policies.Set(ctx, "demo-project", domainiam.Policy{}); err != nil {
		t.Fatal(err)
	}
	_, err := service.GetOperation(ctx, creator, ref.Encode())
	wantStatus(t, "creator removed from the policy polls its old operation", err, apierror.PermissionDenied)
}

func TestFailedCreationEndsTheOperation(t *testing.T) {
	service, memory := newService()
	ref, err := service.CreateProject(ctx, creator, domain.Project{ID: "demo-project"})
	if err != nil {
		t.Fatal(err)
	}
	failed, err := memory.Projects.Get(ctx, "demo-project")
	if err != nil {
		t.Fatal(err)
	}
	failed.Failure = "namespace cloud-demo-project already exists"
	if _, err := memory.Projects.Update(ctx, failed); err != nil {
		t.Fatal(err)
	}
	result, err := service.GetOperation(ctx, creator, ref.Encode())
	if err != nil || !result.State.Done || result.State.Err == nil || result.Project != nil {
		t.Fatalf("failed operation: %+v, %v", result, err)
	}
	if result.State.Err.Status != apierror.FailedPrecondition || result.State.Err.Message != failed.Failure {
		t.Errorf("operation error: %v", result.State.Err)
	}
}

func TestCreateProjectRejections(t *testing.T) {
	service, memory := newService()
	createActive(t, service, memory, "demo-project")

	_, err := service.CreateProject(ctx, creator, domain.Project{ID: "demo-project"})
	wantStatus(t, "duplicate", err, apierror.AlreadyExists)
	_, err = service.CreateProject(ctx, creator, domain.Project{ID: "bad"})
	wantStatus(t, "invalid id", err, apierror.InvalidArgument)
	_, err = service.CreateProject(ctx, stranger, domain.Project{ID: "other-project"})
	wantStatus(t, "without the create permission", err, apierror.PermissionDenied)
	_, err = service.CreateProject(ctx, creator, domain.Project{ID: "reserved-id"})
	wantStatus(t, "reserved id", err, apierror.InvalidArgument)
}

func TestGetAndListAreFilteredByAccess(t *testing.T) {
	service, memory := newService()
	createActive(t, service, memory, "project-a")
	if _, err := memory.Projects.Create(ctx, domain.Project{ID: "project-b", Creator: stranger.Email, CreatorUniqueID: stranger.UniqueID}); err != nil {
		t.Fatal(err)
	}
	memory.Activate("project-b")

	visible, err := service.ListProjects(ctx, creator)
	if err != nil || len(visible) != 1 || visible[0].ID != "project-a" {
		t.Errorf("creator sees %+v, %v", visible, err)
	}
	all, err := service.ListProjects(ctx, admin)
	if err != nil || len(all) != 2 || all[0].ID != "project-a" {
		t.Errorf("administrator sees %+v, %v", all, err)
	}

	projectA, err := service.GetProject(ctx, creator, "project-a")
	if err != nil {
		t.Fatal(err)
	}
	byNumber, err := service.GetProject(ctx, creator, fmt.Sprint(projectA.Number))
	if err != nil || byNumber.ID != "project-a" {
		t.Errorf("get by number: %+v, %v", byNumber, err)
	}
	for _, id := range []string{"project-b", "ghost-project", "999", "0"} {
		_, err := service.GetProject(ctx, creator, id)
		wantStatus(t, "get "+id, err, apierror.PermissionDenied)
	}
	_, err = service.GetProject(ctx, admin, "ghost-project")
	wantStatus(t, "administrator gets a missing project", err, apierror.NotFound)
}

func TestUpdateProject(t *testing.T) {
	service, memory := newService()
	createActive(t, service, memory, "demo-project")
	updated, err := service.UpdateProject(ctx, creator, "demo-project", resourcemanager.ProjectUpdate{
		DisplayName: "Renamed", Labels: map[string]string{"env": "dev"},
	})
	if err != nil || updated.DisplayName != "Renamed" || updated.Labels["env"] != "dev" || updated.ID != "demo-project" {
		t.Errorf("update: %+v, %v", updated, err)
	}
	_, err = service.UpdateProject(ctx, creator, "demo-project", resourcemanager.ProjectUpdate{Labels: map[string]string{"BAD": "x"}})
	wantStatus(t, "invalid label", err, apierror.InvalidArgument)
	_, err = service.UpdateProject(ctx, stranger, "demo-project", resourcemanager.ProjectUpdate{})
	wantStatus(t, "stranger updates", err, apierror.PermissionDenied)
	_, err = service.UpdateProject(ctx, creator, "demo-project", resourcemanager.ProjectUpdate{ID: "other-project"})
	wantStatus(t, "changing the id", err, apierror.InvalidArgument)
	_, err = service.UpdateProject(ctx, creator, "demo-project", resourcemanager.ProjectUpdate{Number: 1})
	wantStatus(t, "changing the number", err, apierror.InvalidArgument)
	if _, err := service.UpdateProject(ctx, creator, "demo-project", resourcemanager.ProjectUpdate{ID: "demo-project", Number: updated.Number}); err != nil {
		t.Errorf("restating the same identity refused: %v", err)
	}
}

func TestDeleteProject(t *testing.T) {
	service, memory := newService()
	createActive(t, service, memory, "demo-project")
	wantStatus(t, "stranger deletes", service.DeleteProject(ctx, stranger, "demo-project"), apierror.PermissionDenied)
	if err := service.DeleteProject(ctx, creator, "demo-project"); err != nil {
		t.Fatal(err)
	}
	_, err := service.GetProject(ctx, creator, "demo-project")
	wantStatus(t, "get after deletion", err, apierror.PermissionDenied)

	if _, err := memory.Projects.Create(ctx, domain.Project{ID: "platform-system"}); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, "deleting the system project", service.DeleteProject(ctx, admin, "platform-system"), apierror.FailedPrecondition)
}

func TestGetOperationRejections(t *testing.T) {
	service, memory := newService()
	ref := createActive(t, service, memory, "demo-project")

	_, err := service.GetOperation(ctx, creator, "cp.not-issued-here")
	wantStatus(t, "foreign name", err, apierror.NotFound)

	otherKind := ref
	otherKind.Kind = "Instance"
	_, err = service.GetOperation(ctx, creator, otherKind.Encode())
	wantStatus(t, "unknown kind", err, apierror.NotFound)

	replaced := ref
	replaced.UID = "uid-of-a-previous-incarnation"
	_, err = service.GetOperation(ctx, creator, replaced.Encode())
	wantStatus(t, "previous incarnation", err, apierror.NotFound)

	deletion := operation.Ref{Verb: operation.VerbDelete, Kind: resourcemanager.ProjectKind, Name: "demo-project", UID: ref.UID}
	pending, err := service.GetOperation(ctx, creator, deletion.Encode())
	if err != nil || pending.State.Done {
		t.Errorf("pending deletion: %+v, %v", pending, err)
	}
	if err := service.DeleteProject(ctx, creator, "demo-project"); err != nil {
		t.Fatal(err)
	}
	done, err := service.GetOperation(ctx, admin, deletion.Encode())
	if err != nil || !done.State.Done || done.State.Err != nil || done.Project != nil {
		t.Errorf("finished deletion: %+v, %v", done, err)
	}
}
