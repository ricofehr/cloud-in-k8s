package resourcemanager_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/apptest"
	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/application/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/application/resourcemanager"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domainiam "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
)

const organizationID = "123"

var (
	organization = domain.OrganizationRef(organizationID)
	alice        = auth.Principal{Email: "alice@platform-system.iam.gserviceaccount.com", UniqueID: "100000000000000000011"}
	bob          = auth.Principal{Email: "bob@platform-system.iam.gserviceaccount.com", UniqueID: "100000000000000000012"}
)

type tree struct {
	service *resourcemanager.Service
	memory  *apptest.Memory
	iam     *iam.Service
}

func newTree(t *testing.T) *tree {
	t.Helper()
	service, memory := newService()
	authorizer := &iam.Authorizer{Policies: memory.Policies, Hierarchy: memory.Hierarchy}
	iamService := &iam.Service{Accounts: memory.Accounts, Policies: memory.Policies, Pools: memory.Pools, Authorizer: authorizer, Now: time.Now}
	for _, principal := range []auth.Principal{creator, stranger, admin, alice, bob} {
		accountID, projectID, _ := domainiam.ParseEmail(principal.Email)
		if _, ok := memory.Projects.Get(ctx, projectID); ok != nil {
			if _, err := memory.Projects.Create(ctx, domain.Project{ID: projectID}); err != nil {
				t.Fatal(err)
			}
			memory.Activate(projectID)
		}
		if _, err := memory.Accounts.Create(ctx, domainiam.ServiceAccount{ProjectID: projectID, AccountID: accountID, UniqueID: principal.UniqueID}); err != nil {
			t.Fatal(err)
		}
	}
	service.Folders, service.Lock, service.Policies = memory.Folders, memory.Lock, iamService
	service.Organization = domain.Organization{ID: organizationID}
	tr := &tree{service: service, memory: memory, iam: iamService}
	tr.bind(t, organization, admin, "roles/resourcemanager.projectCreator")
	return tr
}

func (tr *tree) folder(t *testing.T, name string, parent domain.Ref) domain.Folder {
	t.Helper()
	folder, err := tr.service.CreateFolder(ctx, admin, domain.Folder{DisplayName: name, Parent: parent})
	if err != nil {
		t.Fatalf("create folder %s: %v", name, err)
	}
	return folder
}

func (tr *tree) bind(t *testing.T, node domain.Ref, principal auth.Principal, roles ...string) {
	t.Helper()
	policy, err := tr.iam.GetPolicyOn(ctx, admin, node)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range roles {
		policy.Bindings = append(policy.Bindings, domainiam.Binding{Role: role, Members: []string{domainiam.ServiceAccountMember(principal.Email)}})
	}
	if _, err := tr.iam.SetPolicyOn(ctx, admin, node, policy); err != nil {
		t.Fatal(err)
	}
}

func TestOrganization(t *testing.T) {
	tr := newTree(t)
	tr.bind(t, organization, alice, "roles/resourcemanager.organizationViewer")
	got, err := tr.service.GetOrganization(ctx, alice, organizationID)
	if err != nil || got.ID != organizationID || got.DisplayName != organizationID {
		t.Errorf("describe without a display name: %+v, %v", got, err)
	}
	tr.service.Organization.DisplayName = "Example Corp"
	if got, _ := tr.service.GetOrganization(ctx, alice, organizationID); got.DisplayName != "Example Corp" {
		t.Errorf("display name: %q", got.DisplayName)
	}
	_, err = tr.service.GetOrganization(ctx, alice, "999")
	wantStatus(t, "another organization id", err, apierror.PermissionDenied)
	_, err = tr.service.GetOrganization(ctx, bob, organizationID)
	wantStatus(t, "a caller without rights", err, apierror.PermissionDenied)

	for query, want := range map[string]int{
		"": 1, "displayName=\"Example Corp\"": 1, "displayName=Other": 0, "domain:example.com": 0, "id:" + organizationID: 1,
	} {
		found, err := tr.service.SearchOrganizations(ctx, alice, query)
		if err != nil || len(found) != want {
			t.Errorf("search %q: %+v, %v; want %d", query, found, err, want)
		}
	}
	if found, err := tr.service.SearchOrganizations(ctx, creator, ""); err != nil || len(found) != 0 {
		t.Errorf("search by a caller without rights on the organization: %+v, %v", found, err)
	}
}

func TestOrganizationPolicy(t *testing.T) {
	tr := newTree(t)
	viewer := domainiam.ServiceAccountMember(bob.Email)
	policy, err := tr.service.GetOrganizationPolicy(ctx, admin, organizationID)
	if err != nil {
		t.Fatal(err)
	}
	before := policy
	policy.Bindings = append(slices.Clone(policy.Bindings), domainiam.Binding{Role: "roles/resourcemanager.folderViewer", Members: []string{viewer}})
	written, err := tr.service.SetOrganizationPolicy(ctx, admin, organizationID, policy)
	if err != nil || len(written.Bindings) != len(before.Bindings)+1 {
		t.Fatalf("add a binding: %+v, %v", written, err)
	}
	_, err = tr.service.SetOrganizationPolicy(ctx, admin, organizationID, before)
	wantStatus(t, "stale etag", err, apierror.Aborted)
	_, err = tr.service.GetOrganizationPolicy(ctx, admin, "999")
	wantStatus(t, "another organization", err, apierror.PermissionDenied)
	tr.folder(t, "Engineering", organization)
	if folders, err := tr.service.ListFolders(ctx, bob, organization); err != nil || len(folders) != 1 {
		t.Errorf("folder viewer on the organization lists folders: %+v, %v", folders, err)
	}
	granted, err := tr.service.TestOrganizationPermissions(ctx, bob, organizationID, []string{domainiam.PermFoldersList, domainiam.PermFoldersCreate})
	if err != nil || !slices.Equal(granted, []string{domainiam.PermFoldersList}) {
		t.Errorf("test permissions: %v, %v", granted, err)
	}
	if granted, _ := tr.service.TestOrganizationPermissions(ctx, admin, "999", []string{domainiam.PermFoldersList}); len(granted) != 0 {
		t.Errorf("permissions on another organization: %v", granted)
	}
}

func TestViewerReadsTheHierarchy(t *testing.T) {
	tr := newTree(t)
	tr.bind(t, organization, bob, "roles/viewer")
	tr.folder(t, "Engineering", organization)
	if _, err := tr.service.ListFolders(ctx, bob, organization); err != nil {
		t.Errorf("viewer lists folders: %v", err)
	}
	policy, err := tr.service.GetOrganizationPolicy(ctx, bob, organizationID)
	if err != nil {
		t.Fatalf("viewer reads the organization policy: %v", err)
	}
	_, err = tr.service.SetOrganizationPolicy(ctx, bob, organizationID, policy)
	wantStatus(t, "viewer sets the organization policy", err, apierror.PermissionDenied)
}

func TestFolderLifecycle(t *testing.T) {
	tr := newTree(t)
	engineering := tr.folder(t, "Engineering", organization)
	if engineering.Parent != organization || engineering.State != domain.FolderActive || engineering.DisplayName != "Engineering" {
		t.Errorf("created: %+v", engineering)
	}
	team := tr.folder(t, "Team", engineering.Ref())
	sales := tr.folder(t, "Sales", organization)

	_, err := tr.service.CreateFolder(ctx, admin, domain.Folder{DisplayName: "Engineering", Parent: organization})
	wantStatus(t, "duplicate display name", err, apierror.FailedPrecondition)
	if _, err := tr.service.CreateFolder(ctx, admin, domain.Folder{DisplayName: "Team", Parent: sales.Ref()}); err != nil {
		t.Errorf("same display name under another parent: %v", err)
	}
	_, err = tr.service.CreateFolder(ctx, admin, domain.Folder{DisplayName: "bad/name", Parent: organization})
	wantStatus(t, "invalid display name", err, apierror.InvalidArgument)
	_, err = tr.service.CreateFolder(ctx, admin, domain.Folder{DisplayName: "Ghost", Parent: domain.FolderRef("404")})
	wantStatus(t, "under a folder that does not exist", err, apierror.PermissionDenied)
	_, err = tr.service.CreateFolder(ctx, admin, domain.Folder{DisplayName: "Elsewhere", Parent: domain.OrganizationRef("999")})
	wantStatus(t, "under another organization", err, apierror.PermissionDenied)

	children, err := tr.service.ListFolders(ctx, admin, engineering.Ref())
	if err != nil || len(children) != 1 || children[0].ID != team.ID {
		t.Errorf("children of Engineering: %+v, %v", children, err)
	}
	if top, _ := tr.service.ListFolders(ctx, admin, organization); len(top) != 2 {
		t.Errorf("top-level folders: %+v", top)
	}
	found, err := tr.service.SearchFolders(ctx, admin, resourcemanager.FolderQuery{DisplayName: "Team"})
	if err != nil || len(found) != 2 {
		t.Errorf("search by display name: %+v, %v", found, err)
	}
	if found, _ := tr.service.SearchFolders(ctx, admin, resourcemanager.FolderQuery{Parent: engineering.Ref()}); len(found) != 1 {
		t.Errorf("search by parent: %+v", found)
	}
	for _, id := range []string{team.ID, "404", "not-a-number"} {
		_, err := tr.service.GetFolder(ctx, bob, id)
		wantStatus(t, "get folder "+id+" without rights", err, apierror.PermissionDenied)
	}
	if found, _ := tr.service.SearchFolders(ctx, bob, resourcemanager.FolderQuery{}); len(found) != 0 {
		t.Errorf("search by a caller without rights: %+v", found)
	}

	renamed, err := tr.service.RenameFolder(ctx, admin, team.ID, "Platform", "")
	if err != nil || renamed.DisplayName != "Platform" {
		t.Errorf("rename: %+v, %v", renamed, err)
	}
	if got, _ := tr.service.GetFolder(ctx, admin, team.ID); got.DisplayName != "Platform" {
		t.Errorf("get after rename: %+v", got)
	}
	_, err = tr.service.RenameFolder(ctx, admin, team.ID, "Other", team.Etag)
	wantStatus(t, "rename with a stale etag", err, apierror.Aborted)

	moved, err := tr.service.MoveFolder(ctx, admin, team.ID, sales.Ref())
	if err != nil || moved.Parent != sales.Ref() {
		t.Errorf("move: %+v, %v", moved, err)
	}
	_, err = tr.service.MoveFolder(ctx, admin, sales.ID, team.Ref())
	wantStatus(t, "move under a descendant", err, apierror.FailedPrecondition)

	if _, err := tr.service.CreateProject(ctx, admin, domain.Project{ID: "sales-project", Parent: sales.Ref()}); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, "delete a folder holding a folder and a project", tr.service.DeleteFolder(ctx, admin, sales.ID), apierror.FailedPrecondition)
	if err := tr.service.DeleteFolder(ctx, admin, engineering.ID); err != nil {
		t.Fatalf("delete an empty folder: %v", err)
	}
	_, err = tr.service.GetFolder(ctx, admin, engineering.ID)
	wantStatus(t, "get a deleted folder", err, apierror.PermissionDenied)
	_, err = tr.service.GetFolderPolicy(ctx, admin, engineering.ID)
	wantStatus(t, "policy of a deleted folder", err, apierror.PermissionDenied)
}

func TestFolderRights(t *testing.T) {
	tr := newTree(t)
	a := tr.folder(t, "A", organization)
	sibling := tr.folder(t, "S", organization)
	tr.bind(t, a.Ref(), alice, "roles/resourcemanager.folderCreator")

	created, err := tr.service.CreateFolder(ctx, alice, domain.Folder{DisplayName: "Child", Parent: a.Ref()})
	if err != nil {
		t.Fatalf("folder creator creates under its folder: %v", err)
	}
	_, err = tr.service.RenameFolder(ctx, alice, created.ID, "Renamed", "")
	wantStatus(t, "folder creator renames", err, apierror.PermissionDenied)
	_, err = tr.service.CreateFolder(ctx, alice, domain.Folder{DisplayName: "Child", Parent: sibling.Ref()})
	wantStatus(t, "folder creator creates under a sibling", err, apierror.PermissionDenied)

	tr.bind(t, a.Ref(), bob, "roles/resourcemanager.folderMover")
	_, err = tr.service.MoveFolder(ctx, bob, created.ID, sibling.Ref())
	wantStatus(t, "move without the right on the destination", err, apierror.PermissionDenied)
	if got, _ := tr.service.GetFolder(ctx, admin, created.ID); got.Parent != a.Ref() {
		t.Errorf("a refused move changed the parent: %+v", got)
	}
	tr.bind(t, sibling.Ref(), bob, "roles/resourcemanager.folderCreator")
	if _, err := tr.service.MoveFolder(ctx, bob, created.ID, sibling.Ref()); err != nil {
		t.Errorf("move with both rights: %v", err)
	}
	if left, err := tr.service.TestFolderPermissions(ctx, bob, created.ID, []string{domainiam.PermFoldersMove}); err != nil || len(left) != 0 {
		t.Errorf("a moved folder keeps what its old parent granted: %v, %v", left, err)
	}
	tr.bind(t, sibling.Ref(), alice, "roles/viewer")
	granted, err := tr.service.TestFolderPermissions(ctx, alice, created.ID, []string{domainiam.PermFoldersGet, domainiam.PermFoldersUpdate})
	if err != nil || !slices.Equal(granted, []string{domainiam.PermFoldersGet}) {
		t.Errorf("inherited permissions on a moved folder: %v, %v", granted, err)
	}
}

func TestEleventhLevel(t *testing.T) {
	tr := newTree(t)
	parent := organization
	for level := 1; level <= domain.MaxFolderDepth; level++ {
		parent = tr.folder(t, fmt.Sprintf("Level%d", level), parent).Ref()
	}
	_, err := tr.service.CreateFolder(ctx, admin, domain.Folder{DisplayName: "Level11", Parent: parent})
	wantStatus(t, "eleventh level", err, apierror.FailedPrecondition)
}

func TestConcurrentMovesMakeNoCycle(t *testing.T) {
	for range 20 {
		tr := newTree(t)
		a := tr.folder(t, "A", organization)
		b := tr.folder(t, "B", organization)
		var wg sync.WaitGroup
		wg.Go(func() { _, _ = tr.service.MoveFolder(ctx, admin, a.ID, b.Ref()) })
		wg.Go(func() { _, _ = tr.service.MoveFolder(ctx, admin, b.ID, a.Ref()) })
		wg.Wait()
		gotA, _ := tr.service.GetFolder(ctx, admin, a.ID)
		gotB, _ := tr.service.GetFolder(ctx, admin, b.ID)
		if gotA.Parent == b.Ref() && gotB.Parent == a.Ref() {
			t.Fatal("two concurrent moves made a cycle")
		}
	}
}

func TestProjectsInFolders(t *testing.T) {
	tr := newTree(t)
	a := tr.folder(t, "A", organization)
	b := tr.folder(t, "B", organization)
	tr.bind(t, a.Ref(), alice, "roles/resourcemanager.projectCreator")

	if _, err := tr.service.CreateProject(ctx, alice, domain.Project{ID: "alice-project", Parent: a.Ref()}); err != nil {
		t.Fatalf("create in a folder: %v", err)
	}
	tr.memory.Activate("alice-project")
	if got, _ := tr.service.GetProject(ctx, alice, "alice-project"); got.Parent != a.Ref() {
		t.Errorf("parent: %+v", got.Parent)
	}
	for name, parent := range map[string]domain.Ref{
		"a folder the caller has no right on": b.Ref(), "a folder that does not exist": domain.FolderRef("404"),
		"another organization": domain.OrganizationRef("999"),
	} {
		_, err := tr.service.CreateProject(ctx, alice, domain.Project{ID: "refused-project", Parent: parent})
		wantStatus(t, "create under "+name, err, apierror.PermissionDenied)
	}
	if _, err := tr.memory.Projects.Get(ctx, "refused-project"); !apierror.Is(err, apierror.NotFound) {
		t.Error("a refused creation created the project")
	}
	createActive(t, tr.service, tr.memory, "plain-project")
	if got, _ := tr.service.GetProject(ctx, creator, "plain-project"); got.Parent != organization {
		t.Errorf("a project created without a parent sits under %+v", got.Parent)
	}
}

func TestProjectUpdateAndMove(t *testing.T) {
	tr := newTree(t)
	a := tr.folder(t, "A", organization)
	b := tr.folder(t, "B", organization)
	if _, err := tr.service.CreateProject(ctx, admin, domain.Project{ID: "demo-project", Parent: a.Ref()}); err != nil {
		t.Fatal(err)
	}
	tr.memory.Activate("demo-project")
	tr.bind(t, a.Ref(), alice, "roles/editor")
	current := a.Ref()
	if _, err := tr.service.UpdateProject(ctx, alice, "demo-project", resourcemanager.ProjectUpdate{
		DisplayName: "Renamed", Parent: &current,
	}); err != nil {
		t.Errorf("update sending the current parent: %v", err)
	}

	destination := b.Ref()
	_, err := tr.service.UpdateProject(ctx, alice, "demo-project", resourcemanager.ProjectUpdate{DisplayName: "Renamed", Parent: &destination})
	wantStatus(t, "move by an editor", err, apierror.PermissionDenied)
	tr.bind(t, a.Ref(), bob, "roles/resourcemanager.projectMover")
	_, err = tr.service.UpdateProject(ctx, bob, "demo-project", resourcemanager.ProjectUpdate{DisplayName: "Renamed", Parent: &destination})
	wantStatus(t, "move without the right on the destination", err, apierror.PermissionDenied)
	if got, _ := tr.memory.Projects.Get(ctx, "demo-project"); got.Parent != a.Ref() {
		t.Errorf("a refused move changed the parent: %+v", got.Parent)
	}

	tr.bind(t, b.Ref(), bob, "roles/resourcemanager.projectCreator")
	moved, err := tr.service.UpdateProject(ctx, bob, "demo-project", resourcemanager.ProjectUpdate{DisplayName: "Renamed", Parent: &destination})
	if err != nil || moved.Parent != destination || moved.DisplayName != "Renamed" {
		t.Fatalf("move: %+v, %v", moved, err)
	}
	_, err = tr.service.GetProject(ctx, alice, "demo-project")
	wantStatus(t, "editor of the old folder after the move", err, apierror.PermissionDenied)

	ancestry, err := tr.service.GetAncestry(ctx, admin, "demo-project")
	if want := []domain.Ref{domain.ProjectRef("demo-project"), b.Ref(), organization}; err != nil || !slices.Equal(ancestry, want) {
		t.Errorf("ancestry: %v, %v; want %v", ancestry, err, want)
	}
	nested := tr.folder(t, "Nested", b.Ref())
	to := nested.Ref()
	if _, err := tr.service.UpdateProject(ctx, admin, "demo-project", resourcemanager.ProjectUpdate{DisplayName: "Renamed", Parent: &to}); err != nil {
		t.Fatal(err)
	}
	ancestry, _ = tr.service.GetAncestry(ctx, admin, "demo-project")
	if want := []domain.Ref{domain.ProjectRef("demo-project"), nested.Ref(), b.Ref(), organization}; !slices.Equal(ancestry, want) {
		t.Errorf("ancestry two folders deep: %v; want %v", ancestry, want)
	}

	_, err = tr.service.UpdateProject(ctx, admin, "platform-system", resourcemanager.ProjectUpdate{Parent: &destination})
	wantStatus(t, "move the system project", err, apierror.FailedPrecondition)
}

// movingProjects moves a project to another folder right after the first read of it, as a
// concurrent move would.
type movingProjects struct {
	resourcemanager.ProjectStore
	moveTo *domain.Ref
}

func (m *movingProjects) Get(ctx context.Context, projectID string) (domain.Project, error) {
	project, err := m.ProjectStore.Get(ctx, projectID)
	if destination := m.moveTo; destination != nil && err == nil {
		m.moveTo = nil
		moved := project
		moved.Parent = *destination
		if _, err := m.Update(ctx, moved); err != nil {
			return domain.Project{}, err
		}
	}
	return project, err
}

func TestRenameKeepsAConcurrentMove(t *testing.T) {
	tr := newTree(t)
	a := tr.folder(t, "A", organization)
	b := tr.folder(t, "B", organization)
	if _, err := tr.service.CreateProject(ctx, admin, domain.Project{ID: "demo-project", Parent: a.Ref()}); err != nil {
		t.Fatal(err)
	}
	tr.memory.Activate("demo-project")
	destination := b.Ref()
	tr.service.Projects = &movingProjects{ProjectStore: tr.memory.Projects, moveTo: &destination}
	renamed, err := tr.service.UpdateProject(ctx, admin, "demo-project", resourcemanager.ProjectUpdate{DisplayName: "Renamed"})
	if err != nil || renamed.DisplayName != "Renamed" || renamed.Parent != destination {
		t.Errorf("a rename racing a move: %+v, %v", renamed, err)
	}
}

func TestMoveProbesNoProject(t *testing.T) {
	tr := newTree(t)
	a := tr.folder(t, "A", organization)
	if _, err := tr.service.CreateProject(ctx, admin, domain.Project{ID: "demo-project"}); err != nil {
		t.Fatal(err)
	}
	tr.memory.Activate("demo-project")
	destination := a.Ref()
	move := resourcemanager.ProjectUpdate{ID: "other-project", Parent: &destination}
	_, existing := tr.service.UpdateProject(ctx, stranger, "demo-project", move)
	_, missing := tr.service.UpdateProject(ctx, stranger, "ghost-project", move)
	wantStatus(t, "move-only update of a project the caller cannot see", existing, apierror.PermissionDenied)
	if existing == nil || missing == nil || strings.ReplaceAll(existing.Error(), "demo-project", "ghost-project") != missing.Error() {
		t.Errorf("an existing project answers %v, a missing one %v", existing, missing)
	}
}

// reshapingLock changes the hierarchy once, right after it is taken, as a change that held the
// lock just before would have.
type reshapingLock struct {
	resourcemanager.HierarchyLock
	reshape func()
}

func (r *reshapingLock) Lock(ctx context.Context) (func(), error) {
	unlock, err := r.HierarchyLock.Lock(ctx)
	if reshape := r.reshape; reshape != nil && err == nil {
		r.reshape = nil
		reshape()
	}
	return unlock, err
}

func TestMovesAreAuthorizedUnderTheLock(t *testing.T) {
	tr := newTree(t)
	a := tr.folder(t, "A", organization)
	b := tr.folder(t, "B", organization)
	c := tr.folder(t, "C", organization)
	moving := tr.folder(t, "F", a.Ref())
	if _, err := tr.service.CreateProject(ctx, admin, domain.Project{ID: "demo-project", Parent: a.Ref()}); err != nil {
		t.Fatal(err)
	}
	tr.memory.Activate("demo-project")
	tr.bind(t, a.Ref(), bob, "roles/resourcemanager.folderMover", "roles/resourcemanager.projectMover")
	tr.bind(t, b.Ref(), bob, "roles/resourcemanager.folderCreator", "roles/resourcemanager.projectCreator")
	lock := &reshapingLock{HierarchyLock: tr.service.Lock}
	tr.service.Lock = lock

	lock.reshape = func() {
		folder, _ := tr.memory.Folders.Get(ctx, moving.ID)
		folder.Parent = c.Ref()
		if _, err := tr.memory.Folders.Update(ctx, folder); err != nil {
			t.Fatal(err)
		}
	}
	_, err := tr.service.MoveFolder(ctx, bob, moving.ID, b.Ref())
	wantStatus(t, "move of a folder taken out of the mover's folder meanwhile", err, apierror.PermissionDenied)
	if lock.reshape != nil {
		t.Error("the folder move was refused before taking the lock")
	}

	lock.reshape = func() {
		project, _ := tr.memory.Projects.Get(ctx, "demo-project")
		project.Parent = c.Ref()
		if _, err := tr.memory.Projects.Update(ctx, project); err != nil {
			t.Fatal(err)
		}
	}
	destination := b.Ref()
	_, err = tr.service.UpdateProject(ctx, bob, "demo-project", resourcemanager.ProjectUpdate{DisplayName: "demo-project", Parent: &destination})
	wantStatus(t, "move of a project taken out of the mover's folder meanwhile", err, apierror.PermissionDenied)
	if got, _ := tr.memory.Projects.Get(ctx, "demo-project"); got.Parent != c.Ref() {
		t.Errorf("a refused move changed the parent: %+v", got.Parent)
	}
	if lock.reshape != nil {
		t.Error("the project move was refused before taking the lock")
	}
}
