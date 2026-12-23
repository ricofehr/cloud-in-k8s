# Design

## Context

See proposal.md for motivation. What the code is today, and what that forces:

- **Authorization unions two policies.** `Authorizer.policiesFor`
  (`internal/application/iam/authorizer.go`) reads the administrator policy and, for a project,
  the project's policy; `iam.Allowed` takes any number of policies. An empty project id means
  "the platform policy only", which is how `projects.create` and every workforce pool call are
  checked.
- **The administrator policy** is the `IAMPolicy` named `v1alpha1.PlatformPolicyName` in the
  platform namespace (`internal/infrastructure/kube/store/policies.go`), written only by the
  bootstrap: `EnsureAdmin` for the administrator service account, and
  `Service.SetFederatedAdministrators`, which makes the *federated* members of that policy
  exactly the declared ones. That last rule would wipe every federated binding made through the
  API once the policy is writable.
- **Projects** are the cluster-scoped `Project` custom resource; the controller assigns a random
  project number, creates the namespace and the project policy. The gateway reads everything
  through an **uncached** client (`cmd/cloud-in-k8s/main.go`), so each authorization costs API
  server round trips.
- **The organization id** is a chart value (`organization.id`, default `"0"`) passed to the
  gateway as `iam.Federation.Organization()`; workforce pools check their `parent` against it.
- **The Resource Manager handler** serves only `/cloudresourcemanager/v1/projects…`
  (`internal/infrastructure/httpapi/crmv1`). The router dispatches on the first path segment
  (the service name), so `/cloudresourcemanager/v2/…` and `/v3/…` land in the same handler.
- **Client versions**: `gcloud` 594 uses v1 for projects (a move is a v1 `PUT` with a new
  `parent`) and organizations, and **v2** for folders (`FOLDERS_API_VERSION = 'v2'`); Terraform
  `google_folder` and `google_folder_iam_*` use **v3**, `google_organization_iam_*` v1.
- **Docs are test-checked**: DEEP.md's REST tables (`internal/wiring/deepdoc_test.go`) and the
  role table of `docs/services/iam.md`.

## Goals / Non-Goals

**Goals:**

- One authorization path for every resource: a resource has an ancestry, and the policies of the
  ancestry decide. No caller of `Authorizer` needs to know folders exist.
- Existing stored objects keep their meaning with no migration step.
- Hierarchy mutations (folder create, move, delete; project create, move) can never produce a
  cycle, a folder deeper than 10 levels, or two siblings with one display name, even when they
  race.

**Non-Goals:**

- A cache of the hierarchy in the gateway. The cost is measured first (see Risks).
- Folder operations that stay pending: every folder mutation completes before the API answers.

## Decisions

### D1. The organization policy *is* the administrator policy object

`organizations/{id}:getIamPolicy|setIamPolicy` read and write the existing `IAMPolicy`
`platform`. No copy, no migration, the etag stays its resource version.
*Alternative*: a new `IAMPolicy` named after the organization, with a one-off migration. Rejected:
two objects to keep in step during an upgrade, for no gain.

The store's `GetAdmin`/`SetAdmin` become the organization's policy accessors (renamed
`GetOrganization`/`SetOrganization` in `PolicyStore`); `EnsureAdmin` stays for the bootstrap.

### D2. The bootstrap remembers what it declared

The policy object carries an annotation `cloudk8s.dev/declared-administrators` holding the
federated members the bootstrap last bound. `SetFederatedAdministrators` becomes:

```
previous = annotation (absent on an upgraded install: treat every federated member bound to
           AdministratorRoles as previously declared, which is what the old code guaranteed)
remove   = previous - declared        -> removed from AdministratorRoles bindings only
add      = declared                   -> bound to AdministratorRoles, pinned to its pool
write policy + annotation in one update (etag-checked, retried on conflict)
```

Members bound to other roles, or bound to administrator roles without ever being declared, are
untouched. A member both declared and bound by hand to an administrator role loses that role when
it leaves the declaration: the binding cannot tell who made it, and the declaration wins. This is
documented in `docs/install.md`.
*Alternative*: a separate object holding the declared set. Rejected: two writes that can diverge.

### D3. Ancestry is resolved by the authorizer through a port

A new application port:

```go
// in internal/application/iam
type Hierarchy interface {
    // Ancestors returns the folders above a project or folder, nearest first.
    Ancestors(ctx context.Context, resource resourcemanager.Ref) ([]resourcemanager.Ref, error)
}
```

`Authorizer.Require(ctx, caller, projectID, perm)` keeps its signature (every existing call site
is project-scoped); an empty project id now means "the organization". A new
`RequireOn(ctx, caller, ref, perm)` checks a folder or the organization. Both build the list
`[organization policy, folder policies (root first), own policy]` and hand it to `iam.Allowed`,
which already unions.

`resourcemanager.Ref` is `{Type: organization|folder|project, ID}`. The domain package gets the
pure rules: `Ancestry` validation (depth ≤ 10, no cycle) and the display-name rule.

*Alternative*: denormalize the ancestry onto each project and folder. Rejected: a folder move
would rewrite every descendant, non-atomically.

### D4. Storage of folders

- A cluster-scoped `Folder` custom resource, `spec: {displayName, parent}`, object name = the
  numeric folder id. The id is drawn at random in the project number range of folders
  (`100_000_000_000`…), created with `Create`, and drawn again on `AlreadyExists`.
- No status: a stored folder is always `ACTIVE` (deletion is immediate), and `createTime` is the
  object's creation timestamp; `helm.sh/resource-policy=keep` and Argo CD `Prune=false`
  annotations as on `Project`.
- A folder's IAM policy is an `IAMPolicy` named `folder-<id>` in the platform namespace, created
  with the folder (creator bound to nothing: GCP grants nothing on folder creation) and deleted
  with it, with an owner reference to the `Folder` so that a crash between the two never leaves a
  policy behind.
- `Project.spec.parent` (`organizations/<id>` or `folders/<id>`, optional). Empty reads as the
  organization: no migration of stored projects.

No controller: folders have no cluster side effect, so the API writes them synchronously and
returns operations that are already `done` (v2 and v3 both return an `Operation`).

### D5. Hierarchy mutations are serialized by a Lease

Every mutation that can change the shape of the tree (folder create, rename, move, delete;
project create in a folder, project move) runs under a `coordination.k8s.io` `Lease` named
`hierarchy` in the platform namespace:

```
acquire: create the Lease (holder = pod name + request id, duration 15 s)
         AlreadyExists and not expired -> wait 100 ms, retry, give up after 5 s with ABORTED
         expired -> take it over by update with the resourceVersion read (conflict -> retry)
check:   list folders fresh, validate depth, cycle, sibling name, parent existence
write:   the Folder / Project change
release: delete the Lease with a precondition on its resourceVersion
```

A gateway that dies holding it blocks hierarchy mutations for at most 15 s; every other call is
unaffected. The check-and-write takes a few API round trips, far below the duration.
*Alternatives*: an optimistic counter object written before or after the mutation. Rejected:
written before, a racing mutation validates against a tree that does not hold the first one yet;
written after, the first mutation has to be rolled back on conflict, a second write that can fail.
No lock at all is rejected too: two concurrent moves (A under B, B under A) make a cycle.

The authorizer also bounds its walk at 10 levels and stops at a missing folder, so a corrupted
tree degrades to "fewer inherited rights", never to a loop.

### D6. Routes and handlers

`crmv1` keeps projects and gains `organizations/{id}` (`get`, v1 `organizations:search`,
`:getIamPolicy`, `:setIamPolicy`, `:testIamPermissions`) and `projects/{id}:getAncestry`. Folders
are one use case served twice by a new `crmfolders` package, the versions differing only in shape:

| | v2 (gcloud) | v3 (Terraform) |
|---|---|---|
| create | `POST /v2/folders?parent=…`, body without parent | `POST /v3/folders`, parent in the body |
| list | `GET /v2/folders?parent=…` | `GET /v3/folders?parent=…` |
| search | `POST /v2/folders:search`, body `{query}` | `GET /v3/folders:search?query=…` |
| move | `POST /v2/folders/{id}:move`, `destinationParent` | `POST /v3/folders/{id}:move`, `destinationParent` |
| state field | `lifecycleState` | `state`, plus `etag` |

Get, patch, delete and the three IAM methods have the same paths under each version. The
handler maps per version; the application layer sees one `Folder`. The search query language is
the subset both clients send: `displayName=…`, `parent=…`, `state=…` (v2 `lifecycleState=…`),
joined by `AND`; anything else is `INVALID_ARGUMENT`.

Folder changes return operations that are already done, named
`operations/folders.<version>.<id>`; v1 `operations.get` answers them too, reading the folder
with `folders.get`, because the Terraform provider reads a new folder's id there even when the
create call returned it done. The provider also reads `GET /v3/effectiveTags?parent=…` for
every folder: the platform has no tags, so a caller who may read the parent gets an empty list.
`gcloud projects move` is beta-only; the end-to-end suite sends the same read and update.

`v3/projects` is not served in this change (no client of the platform needs it yet); the
Terraform docs gain `resource_manager_v3_custom_endpoint` pointing at
`…/cloudresourcemanager/v3/` for the folder resources.

### D7. Permission placement

| Call | Checked on | Permission |
|---|---|---|
| project create | parent | `resourcemanager.projects.create` |
| project move (`PUT` with a new parent) | project, then destination | `projects.move`, then `projects.create` |
| folder create | parent | `folders.create` |
| folder move | folder, then destination | `folders.move`, then `folders.create` |
| folder get, list children, IAM | folder (list: parent, then filter on `get`) | `folders.get`, `folders.list`, … |
| folder search | each candidate | `folders.get` |
| organization get / search | organization | `organizations.get` |
| workforce pools | organization | unchanged permissions |

A `403` is answered for a folder or parent that does not exist, as for projects, so ids cannot
be probed.

### D8. Roles

Added to `internal/domain/iam/roles.go` with GCP's names and permission sets restricted to the
permissions the platform knows. `roles/resourcemanager.projectCreator` already exists and keeps
its meaning; it now takes effect on folders too. `roles/viewer` gains `folders.get|list`,
`organizations.get` and the two `getIamPolicy`; `roles/editor` gains `folders.update`;
`roles/owner` gains every folder and organization permission.

## Risks / Trade-offs

- **[More round trips per call]** With the uncached client an authorization becomes: project
  (for its parent), folder chain, organization policy, folder policies, project policy. →
  Read folder policies with one `List` of `IAMPolicy` in the platform namespace (label
  `cloudk8s.dev/policy-of=folder`) and folders with one `List` when the parent is a folder;
  a project directly under the organization costs one extra `Get` (the project) over today.
  The e2e suites' timing is the check; a cached client is the follow-up if it regresses.
- **[Hand-made administrator bindings removed]** D2's rule removes an administrator role from a
  member that leaves the declaration even if someone also bound it by hand. → Documented; the
  alternative cannot be built without recording who made each binding.
- **[Orphan project]** A project created in a folder while that folder is deleted. → D5 serializes
  both; the authorizer treats a missing parent as the organization's child, so the project stays
  reachable by organization administrators who can move it.
- **[gcloud regional endpoint quirks]** None for folders (global). Noted for the tags change.

## Migration Plan

- Upgrade: the chart adds the `Folder` CRD, RBAC for it, the
  `organization.displayName` value, and the gateway's Role gains `leases` (get, create, update, delete) in the platform namespace. Existing projects have no `parent` and read as children of the
  organization; the administrator policy is served as the organization policy as is. The first
  bootstrap run after the upgrade writes the declared-administrators annotation.
- Rollback: an older gateway ignores `Folder` objects and `spec.parent`; projects inside folders
  lose the inherited bindings (only their own and the administrator policy apply). Folders must
  be deleted by hand (`kubectl delete folders.cloudk8s.dev --all`) after a rollback if the next
  upgrade is not planned. The annotation is harmless to the old bootstrap.
