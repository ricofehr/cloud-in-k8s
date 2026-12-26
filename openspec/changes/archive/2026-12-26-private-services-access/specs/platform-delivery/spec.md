## MODIFIED Requirements

### Requirement: The network backend is optional
The chart SHALL install and run on a cluster without a network backend, which is its default.
With the backend disabled, the Compute API SHALL still serve regions and zones and SHALL answer
calls on networks, subnetworks, firewall rules, routers and global addresses, and the Service
Networking API SHALL answer every call, with status `UNIMPLEMENTED`, and the platform's workloads
SHALL hold no access rights on the backend's resource kinds.

#### Scenario: Installation without a network backend
- **WHEN** the chart is installed with default values on a cluster that has no network backend
- **THEN** all workloads become ready, projects and IAM work, and inserting a network answers
  HTTP 501 naming the missing backend

#### Scenario: Backend enabled but not installed
- **WHEN** the chart is installed with the backend enabled on a cluster where it is missing
- **THEN** the controller reports not-ready and its log names the missing resource kinds

### Requirement: Backend objects follow their platform resource
Everything the platform creates in the cluster for a network, subnetwork, firewall rule, router,
address, Service Networking connection or producer subnetwork SHALL be labelled with its project
and resource, SHALL be removed when that resource or its project is deleted, and SHALL never be
adopted from, nor shared with, an object the platform did not create for that same resource.

#### Scenario: Project deleted
- **WHEN** a project holding networking resources is deleted
- **THEN** no object carrying that project's label remains in the cluster

#### Scenario: Resource created again under the same name
- **WHEN** a network is deleted and a network of the same name is created in the same project
- **THEN** the new network uses backend objects of its own, and nothing attached to the earlier
  network is attached to it

#### Scenario: Gateway of a network
- **WHEN** a network's NAT is removed and its last instance with an external IP is deleted
- **THEN** the gateway made for that network is removed

#### Scenario: Producer side of a connection
- **WHEN** a Service Networking connection is deleted
- **THEN** the producer side made for it is removed, and the network's own backend objects no
  longer refer to it

## ADDED Requirements

### Requirement: Private services access configuration through chart values
The chart SHALL take from its values the project quota of global internal addresses, and the
link-local block the platform takes peering endpoints from, which defaults to
`169.254.128.0/17`. It SHALL reject at install time a block outside `169.254.0.0/16` or smaller
than `/24`.

#### Scenario: Default values
- **WHEN** the chart is rendered with default values
- **THEN** the quota of global internal addresses is 10 and peering endpoints come from
  `169.254.128.0/17`

#### Scenario: Endpoint block outside link-local space
- **WHEN** the chart is rendered with a peering endpoint block of `10.0.0.0/24`
- **THEN** rendering fails with a message naming the block
