# Proposal

## Why

The platform has projects and nothing above them. Access that spans projects lives in a
platform-wide administrator policy that only the bootstrap writes, so the only way to hand
someone rights over several projects is to bind them project by project, or to make them a
platform administrator. Google Cloud solves this with the resource hierarchy: an organization,
folders under it, projects under those, and IAM policies inherited down the tree.

The hierarchy is also what the next changes stand on: secure tags are defined under an
organization or a project, and hierarchical firewall policies attach to the organization and to
folders. The installation already names one organization (`organization.id`, the parent of every
workforce pool); this change makes it a resource.

## What Changes

- **Organization**: the one organization of the installation, `organizations/{organization.id}`,
  is served through the Resource Manager v1 API: `get`, `search`, `getIamPolicy`,
  `setIamPolicy` and `testIamPermissions`. `gcloud organizations list|describe|add-iam-policy-binding`
  and Terraform `google_organization_iam_*` work.
- **The administrator policy becomes the organization's IAM policy**: same object, no data
  migration. It is writable through the API by callers holding
  `resourcemanager.organizations.setIamPolicy`. The bootstrap keeps owning only what it declares
  (the administrator service account and the declared federated administrators): it adds them
  back and removes only the members it declared before and no longer declares, leaving every
  other binding alone. **BREAKING** for nobody: bindings were never written there by the API.
- **Folders**: create, get, list, search, patch (display name), move, delete, and IAM get, set
  and test, on the v2 paths `gcloud resource-manager folders` uses and on the v3 paths Terraform
  `google_folder` uses. A folder's parent is the organization or another folder, at most 10
  levels deep; display names are unique among siblings; only an empty folder can be deleted, at
  once and for good.
- **Projects get a parent**: `parent` on create (organization or folder, the organization when
  omitted), a move by updating the parent (`gcloud projects move`), `getAncestry`, and `parent.type`
  / `parent.id` filters on list. Projects stored before this change are under the organization.
- **IAM is inherited**: a permission is granted on a resource when a binding in its policy or in
  the policy of any ancestor grants it. Bindings on one branch grant nothing on another.
  Creating a project is authorized on its parent, moving it on the project and on the destination.
- **New predefined roles**: `roles/resourcemanager.organizationAdmin`, `organizationViewer`,
  `folderAdmin`, `folderCreator`, `folderEditor`, `folderViewer`, `folderMover` and
  `projectMover`; the existing `projectCreator` now also applies on folders; owner, editor and
  viewer gain the matching folder and organization permissions.

Not in this change: organization policy constraints, several organizations per installation,
liens, the deletion grace period of folders, tags and hierarchical firewall policies (the next
change, `network-firewall-policies`, builds on this one).

## Capabilities

### New Capabilities

- `organizations`: the organization of the installation as a resource, its IAM policy and who
  owns which of its bindings.
- `folders`: folders, their lifecycle, nesting, moves and IAM policies.

### Modified Capabilities

- `resource-manager`: projects have a parent, can be moved, report their ancestry and can be
  filtered by parent; creation is authorized on the parent.
- `iam`: permissions are inherited from the ancestors of a resource; the administrator policy is
  the organization's; new predefined roles.
- `platform-delivery`: the bootstrap owns only the bindings it declares in the organization
  policy; federated administrators removed from the values lose their rights without touching
  bindings made through the API.

## Impact

- Branch: `feat/organization-layer`.
- Domain: `internal/domain/resourcemanager` gains the organization, folder and parent models and
  the ancestry; `internal/domain/iam` gains the roles and permissions.
- Application: `internal/application/resourcemanager` gains organization and folder use cases and
  the project move; `internal/application/iam` checks permissions along the ancestry
  (`Authorizer`) and reconciles only the declared administrators.
- Infrastructure: a cluster-scoped `Folder` custom resource with a generated CRD and its store,
  folder policies stored as `IAMPolicy` objects in the platform namespace, `Project.spec.parent`,
  the v2 and v3 folder handlers next to `crmv1` (no controller: folders are written
  synchronously), a `Lease` serializing hierarchy changes, chart RBAC for both.
- Docs: `docs/services/resource-manager.md` (folders and organizations no longer refused),
  `docs/services/iam.md` (inheritance, roles), `docs/install.md` (organization policy and what
  the bootstrap owns), README (Terraform `resource_manager_v3_custom_endpoint`), `DEEP.md` REST
  tables and design sections.
- Tests: unit tests on the ancestry and inheritance rules; the gcloud end-to-end suite covers
  organizations, folders and project moves; the Terraform fixture adds `google_folder` and
  `google_folder_iam_member`.
- Consumers: nothing changes for existing callers; a project and a policy read before keep their
  meaning.
