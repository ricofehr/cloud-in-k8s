# Spec Delta

## MODIFIED Requirements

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
The Compute API SHALL refuse the creation of a network, subnetwork, firewall rule, router or disk
that would take a project past the installation's quota for that kind, which defaults to 15
networks, 100 subnetworks, 200 firewall rules, 10 routers and 100 disks per project. It SHALL
also refuse the creation or resize of a disk that would take the total size of a project's disks
past the installation's quota, which defaults to 500 GB.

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
