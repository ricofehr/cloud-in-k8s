# compute-core Specification

## Purpose
Compute core covers what every Compute Engine resource of the platform shares: the regions and
zones it exposes, how resources are represented and referenced, and the list and error
conventions of the Compute API.

## Requirements

### Requirement: Compute API endpoint
The gateway SHALL serve the Compute Engine v1 REST API below the `/compute/` path prefix, so that
`gcloud` and the Terraform Google provider work unmodified once their Compute endpoint is
overridden.

#### Scenario: Endpoint override
- **WHEN** a client configured with the Compute endpoint `https://<host>/compute/v1/` lists the
  networks of a project
- **THEN** the gateway answers as the Compute API would for
  `GET /compute/v1/projects/<project>/global/networks`

#### Scenario: Project that does not exist or is not visible
- **WHEN** a caller addresses a Compute resource in a project it holds no permission on, whether
  that project exists or not
- **THEN** the API answers HTTP 403

### Requirement: Regions and zones
The Compute API SHALL expose, read-only and identically in every project, the regions and zones
named in the installation's configuration, each zone belonging to one region, all with status
`UP`.

#### Scenario: List regions
- **WHEN** a caller holding `compute.regions.list` lists regions on an installation configured
  with region `us-central1` and zone `us-central1-a`
- **THEN** the response holds exactly `us-central1`, whose `zones` names `us-central1-a`

#### Scenario: Get a zone
- **WHEN** a permitted caller gets zone `us-central1-a`
- **THEN** the response has `status` `UP` and a `region` link to `us-central1`

#### Scenario: Unknown region
- **WHEN** a caller gets, or creates a regional resource in, a region the installation does not
  name
- **THEN** the API answers HTTP 404

### Requirement: Compute resource representation
Every Compute resource SHALL carry its `kind`, a `name`, a numeric `id` that is unique and never
reused, a `creationTimestamp` and a `selfLink` rooted at the gateway's public Compute endpoint;
regional resources SHALL also carry a `region` link and zonal resources a `zone` link.

#### Scenario: Resource created again under the same name
- **WHEN** a resource is deleted and one with the same name is created
- **THEN** the new resource has a different `id`

#### Scenario: Self link
- **WHEN** a caller gets network `net-a` of project `demo-project`
- **THEN** its `selfLink` ends with `/compute/v1/projects/demo-project/global/networks/net-a` and
  getting that URL returns the same resource

#### Scenario: Zonal resource
- **WHEN** a caller gets disk `data-1` of zone `us-central1-a` in project `demo-project`
- **THEN** its `selfLink` ends with
  `/compute/v1/projects/demo-project/zones/us-central1-a/disks/data-1` and its `zone` links to
  `us-central1-a`

### Requirement: Resource names
The Compute API SHALL accept as resource name only 1 to 63 characters, lowercase letters, digits
and hyphens, starting with a letter and not ending with a hyphen.

#### Scenario: Invalid name
- **WHEN** a caller creates a resource named `Net_A`
- **THEN** the API answers HTTP 400

#### Scenario: Duplicate name
- **WHEN** a caller creates a resource whose name is already taken in the same project and scope
- **THEN** the API answers HTTP 409

### Requirement: References between resources
Where a resource refers to another, the Compute API SHALL accept a full URL on any host, a path
starting at `projects/`, a path relative to the project, or a bare name, and SHALL return the
reference as a full `selfLink`. A reference to a resource of another project SHALL be refused,
except a reference to an image or image family of an image project of the installation.

#### Scenario: Equivalent reference forms
- **WHEN** a subnetwork is created with `network` given as `global/networks/net-a`
- **THEN** it is created in network `net-a` and returned with the network's full `selfLink`

#### Scenario: Referenced resource does not exist
- **WHEN** a resource is created with a reference to a resource that does not exist
- **THEN** the API answers HTTP 404 and creates nothing

#### Scenario: Cross-project reference
- **WHEN** a resource of project A refers to a network of project B
- **THEN** the API answers HTTP 400

#### Scenario: Reference to a public image
- **WHEN** a disk of project A is created with `sourceImage`
  `https://www.googleapis.com/compute/v1/projects/debian-cloud/global/images/family/debian-12`
- **THEN** the reference is accepted and returned as the `selfLink` of an image of `debian-cloud`
  on the gateway

### Requirement: Compute list conventions
Compute list methods SHALL return `kind`, `id`, `selfLink` and an `items` array ordered by name,
SHALL honour `maxResults` and `pageToken`, and SHALL return `nextPageToken` whenever more results
remain. Aggregated lists SHALL return `items` keyed by scope, `regions/<region>`,
`zones/<zone>` or `global`.

#### Scenario: Result set larger than the page
- **WHEN** a client lists three networks with `maxResults=2`
- **THEN** the response holds two networks and a `nextPageToken`, and the call repeated with that
  token returns the third and no token

#### Scenario: Empty collection
- **WHEN** a client lists a collection that holds nothing
- **THEN** the response is a list resource without `items` and without `nextPageToken`

#### Scenario: Aggregated list
- **WHEN** a client requests the aggregated list of subnetworks of a project
- **THEN** each configured region appears as a key `regions/<region>` holding its subnetworks

#### Scenario: Aggregated list of a zonal collection
- **WHEN** a client requests the aggregated list of disks of a project
- **THEN** each configured zone appears as a key `zones/<zone>` holding its disks

### Requirement: Compute error details
Error responses of the Compute API SHALL carry, besides the common error body, an `errors` array
whose first entry holds the `message` and the Compute `reason` of the failure, such as
`notFound`, `alreadyExists`, `invalid`, `forbidden` or `resourceInUseByAnotherResource`.

#### Scenario: Resource not found
- **WHEN** a permitted caller gets a network that does not exist
- **THEN** the API answers HTTP 404 with `error.errors[0].reason` `notFound`

#### Scenario: Resource in use
- **WHEN** a caller deletes a resource that another resource depends on
- **THEN** the API answers HTTP 400 with `error.errors[0].reason`
  `resourceInUseByAnotherResource` and names the dependent resource

### Requirement: Compute permissions
Every Compute method SHALL require the Google permission of the same name on the project it
addresses, `compute.<collection>.<verb>`, and list methods SHALL require the `list` permission.
Reading the images of an image project SHALL require authentication only.

#### Scenario: Viewer cannot create
- **WHEN** a service account bound only to `roles/viewer` creates a network
- **THEN** the API answers HTTP 403 and creates nothing

#### Scenario: Viewer can read
- **WHEN** a service account bound only to `roles/viewer` lists networks, subnetworks, firewall
  rules, routers, regions and zones
- **THEN** every call succeeds

#### Scenario: Image project read without a role
- **WHEN** an authenticated service account holding no role gets an image of an image project
- **THEN** the call succeeds

#### Scenario: Other collections of an image project
- **WHEN** a caller lists the networks or the disks of an image project
- **THEN** the API answers HTTP 403

### Requirement: Project quotas
The Compute API SHALL refuse the creation of a network, subnetwork, firewall rule, router, disk or
static address that would take a project past the installation's quota for that kind, which
defaults to 15 networks, 100 subnetworks, 200 firewall rules, 10 routers, 100 disks and 8 static
addresses per project. It SHALL also refuse the creation or resize of a disk that would take the
total size of a project's disks past the installation's quota, which defaults to 500 GB.

#### Scenario: Quota reached
- **WHEN** a project holds its quota of networks and a caller inserts one more
- **THEN** the API answers HTTP 429 with status `RESOURCE_EXHAUSTED` and reason `quotaExceeded`,
  and creates nothing

#### Scenario: Quotas are per project
- **WHEN** one project holds its quota of networks
- **THEN** another project can still create networks

#### Scenario: Total disk size reached by a resize
- **WHEN** a project's disks total 490 GB and a caller resizes one of them by 20 GB on an
  installation with the default quota
- **THEN** the API answers HTTP 429 with reason `quotaExceeded` and the disk is unchanged

#### Scenario: Static address quota reached
- **WHEN** a project holds 8 static addresses on an installation with the default quota and a
  caller inserts one more
- **THEN** the API answers HTTP 429 with reason `quotaExceeded` and creates nothing

#### Scenario: Static addresses reserved at the same moment
- **WHEN** several addresses are inserted at the same moment in a project that has room for one
- **THEN** one gets an IP, and the operations of the others end with an `error` naming the quota,
  without an IP having been held for them

### Requirement: A resource being deleted takes no new dependents
The Compute API SHALL refuse to create a subnetwork, firewall rule or router in a network whose
deletion has started.

#### Scenario: Subnetwork in a network being deleted
- **WHEN** a caller inserts a subnetwork in a network whose delete operation is still running
- **THEN** the API answers HTTP 400 with status `FAILED_PRECONDITION`

### Requirement: Global internal address quota
The Compute API SHALL refuse the creation of a global internal address that would take a project
past the installation's quota of global internal addresses, which defaults to 10 per project,
with HTTP 429, status `RESOURCE_EXHAUSTED` and reason `quotaExceeded`.

#### Scenario: Global internal address quota reached
- **WHEN** a project holds 10 global addresses on an installation with the default quota and a
  caller inserts one more
- **THEN** the API answers HTTP 429 with reason `quotaExceeded` and creates nothing

#### Scenario: Quota is per project
- **WHEN** one project holds its quota of global addresses
- **THEN** another project can still insert global addresses
