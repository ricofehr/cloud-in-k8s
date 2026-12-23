package iam_test

import (
	"slices"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/application/apptest"
	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/application/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
)

var (
	folderOwner  = auth.Principal{Email: "folder-owner@project-b.iam.gserviceaccount.com", UniqueID: "100000000000000000021"}
	folderEditor = auth.Principal{Email: "folder-editor@project-b.iam.gserviceaccount.com", UniqueID: "100000000000000000022"}
	orgViewer    = auth.Principal{Email: "org-viewer@project-b.iam.gserviceaccount.com", UniqueID: "100000000000000000023"}
)

// hierarchy holds folder A with folder B inside it, and folder S beside A; project A sits in B.
type hierarchy struct {
	service *iam.Service
	memory  *apptest.Memory
	a, b, s resourcemanager.Folder
}

func newHierarchy(t *testing.T) *hierarchy {
	t.Helper()
	service, memory := newService(t)
	organization := resourcemanager.OrganizationRef("0")
	create := func(name string, parent resourcemanager.Ref) resourcemanager.Folder {
		folder, err := memory.Folders.Create(ctx, resourcemanager.Folder{DisplayName: name, Parent: parent})
		if err != nil {
			t.Fatal(err)
		}
		return folder
	}
	h := &hierarchy{service: service, memory: memory}
	h.a = create("A", organization)
	h.b = create("B", h.a.Ref())
	h.s = create("S", organization)
	h.moveProject(t, projectA, h.b.Ref())
	return h
}

func (h *hierarchy) moveProject(t *testing.T, projectID string, parent resourcemanager.Ref) {
	t.Helper()
	project, _ := h.memory.Projects.Get(ctx, projectID)
	project.Parent = parent
	if _, err := h.memory.Projects.Update(ctx, project); err != nil {
		t.Fatal(err)
	}
}

func (h *hierarchy) bindOnFolder(t *testing.T, folder resourcemanager.Folder, principal auth.Principal, role string) {
	t.Helper()
	member := domain.ServiceAccountMember(principal.Email)
	if _, err := h.memory.Policies.SetFolder(ctx, folder.ID, domain.Policy{
		Bindings:  []domain.Binding{{Role: role, Members: []string{member}}},
		MemberIDs: map[string]string{member: principal.UniqueID},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestOrganizationBindingReachesEverything(t *testing.T) {
	h := newHierarchy(t)
	h.memory.SetAdminPolicy(domain.Grant(orgViewer.Identity(), "roles/viewer"))
	authorizer := h.service.Authorizer
	for _, resource := range []resourcemanager.Ref{
		resourcemanager.ProjectRef(projectA), resourcemanager.ProjectRef(projectB), h.a.Ref(), h.b.Ref(), h.s.Ref(),
	} {
		permission := domain.PermProjectsGet
		if resource.Type == resourcemanager.TypeFolder {
			permission = domain.PermFoldersGet
		}
		if err := authorizer.RequireOn(ctx, orgViewer, resource, permission); err != nil {
			t.Errorf("organization viewer on %v: %v", resource, err)
		}
	}
}

func TestFolderBindingReachesNestedProjects(t *testing.T) {
	h := newHierarchy(t)
	h.bindOnFolder(t, h.a, folderEditor, "roles/editor")
	if err := h.service.Authorizer.Require(ctx, folderEditor, projectA, domain.PermProjectsUpdate); err != nil {
		t.Errorf("editor of folder A on a project two levels down: %v", err)
	}
	got, err := h.service.TestPermissions(ctx, folderEditor, projectA, []string{domain.PermProjectsUpdate, domain.PermProjectsDelete})
	if err != nil || !slices.Equal(got, []string{domain.PermProjectsUpdate}) {
		t.Errorf("testIamPermissions with inherited permissions: %v, %v", got, err)
	}
	got, err = h.service.TestPermissionsOn(ctx, folderEditor, h.b.Ref(), []string{domain.PermFoldersUpdate, domain.PermFoldersDelete})
	if err != nil || !slices.Equal(got, []string{domain.PermFoldersUpdate}) {
		t.Errorf("testIamPermissions on a nested folder: %v, %v", got, err)
	}
	wantStatus(t, "editor of folder A on a project under the organization",
		h.service.Authorizer.Require(ctx, folderEditor, projectB, domain.PermProjectsGet), apierror.PermissionDenied)
	wantStatus(t, "editor of folder A on the organization",
		h.service.Authorizer.RequireOn(ctx, folderEditor, resourcemanager.OrganizationRef("0"), domain.PermOrganizationsGet), apierror.PermissionDenied)
}

func TestSiblingFoldersAreIsolated(t *testing.T) {
	h := newHierarchy(t)
	h.bindOnFolder(t, h.s, folderOwner, "roles/owner")
	h.moveProject(t, projectB, h.s.Ref())
	if _, err := h.service.ListServiceAccounts(ctx, folderOwner, projectB); err != nil {
		t.Errorf("owner of folder S in a project of S: %v", err)
	}
	_, err := h.service.ListServiceAccounts(ctx, folderOwner, projectA)
	wantStatus(t, "owner of folder S in a project of a sibling folder", err, apierror.PermissionDenied)
	wantStatus(t, "owner of folder S on folder A",
		h.service.Authorizer.RequireOn(ctx, folderOwner, h.a.Ref(), domain.PermFoldersGet), apierror.PermissionDenied)
}

func TestMovedProjectLosesTheOldInheritance(t *testing.T) {
	h := newHierarchy(t)
	h.bindOnFolder(t, h.a, folderEditor, "roles/editor")
	h.moveProject(t, projectA, h.s.Ref())
	wantStatus(t, "editor of the old folder after the move",
		h.service.Authorizer.Require(ctx, folderEditor, projectA, domain.PermProjectsGet), apierror.PermissionDenied)
}

func TestMissingFolderStopsTheWalk(t *testing.T) {
	h := newHierarchy(t)
	h.memory.SetAdminPolicy(domain.Grant(orgViewer.Identity(), "roles/viewer"))
	h.bindOnFolder(t, h.a, folderEditor, "roles/editor")
	if err := h.memory.Folders.Delete(ctx, h.a.ID); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, "binding of a folder that is gone",
		h.service.Authorizer.Require(ctx, folderEditor, projectA, domain.PermProjectsGet), apierror.PermissionDenied)
	if err := h.service.Authorizer.Require(ctx, orgViewer, projectA, domain.PermProjectsGet); err != nil {
		t.Errorf("the organization still reaches a project under a broken branch: %v", err)
	}
}

func TestFolderOwnerIsNotPoolAdministrator(t *testing.T) {
	h := newHierarchy(t)
	h.bindOnFolder(t, h.a, folderOwner, "roles/owner")
	workforce := &iam.Workforce{
		Pools: h.memory.Pools, Providers: h.memory.Providers, Authorizer: h.service.Authorizer,
		Federation: domain.Federation{OrganizationID: "0"},
	}
	_, err := workforce.ListPools(ctx, folderOwner, "organizations/0")
	wantStatus(t, "owner of a folder listing workforce pools", err, apierror.PermissionDenied)
}

func TestFolderAndOrganizationPolicies(t *testing.T) {
	h := newHierarchy(t)
	admin := auth.Principal{Email: "platform-admin@project-b.iam.gserviceaccount.com", UniqueID: "100000000000000000024"}
	h.memory.SetAdminPolicy(domain.Grant(admin.Identity(), "roles/resourcemanager.organizationAdmin"))
	viewer := domain.ServiceAccountMember(viewerA.Email)

	policy, err := h.service.GetPolicyOn(ctx, admin, h.b.Ref())
	if err != nil {
		t.Fatal(err)
	}
	policy.Bindings = []domain.Binding{{Role: "roles/viewer", Members: []string{viewer}}}
	written, err := h.service.SetPolicyOn(ctx, admin, h.b.Ref(), policy)
	if err != nil || len(written.Bindings) != 1 {
		t.Fatalf("set the folder policy: %+v, %v", written, err)
	}
	if stored, _ := h.memory.Policies.GetFolder(ctx, h.b.ID); stored.MemberIDs[viewer] != viewerA.UniqueID {
		t.Errorf("the new member is not pinned to its account: %+v", stored.MemberIDs)
	}
	_, err = h.service.SetPolicyOn(ctx, admin, h.b.Ref(), policy)
	wantStatus(t, "stale etag", err, apierror.Aborted)
	_, err = h.service.GetPolicyOn(ctx, admin, resourcemanager.FolderRef("999"))
	wantStatus(t, "a folder that does not exist", err, apierror.PermissionDenied)

	organization := resourcemanager.OrganizationRef("0")
	orgPolicy, err := h.service.GetPolicyOn(ctx, admin, organization)
	if err != nil {
		t.Fatal(err)
	}
	orgPolicy.Bindings = append(orgPolicy.Bindings, domain.Binding{Role: "roles/resourcemanager.folderViewer", Members: []string{viewer}})
	if _, err := h.service.SetPolicyOn(ctx, admin, organization, orgPolicy); err != nil {
		t.Fatal(err)
	}
	if err := h.service.Authorizer.RequireOn(ctx, viewerA, h.s.Ref(), domain.PermFoldersGet); err != nil {
		t.Errorf("folder viewer on the organization: %v", err)
	}
	_, err = h.service.SetPolicyOn(ctx, viewerA, organization, orgPolicy)
	wantStatus(t, "folder viewer setting the organization policy", err, apierror.PermissionDenied)
}
