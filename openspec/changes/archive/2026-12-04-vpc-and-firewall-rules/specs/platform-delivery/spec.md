# Spec Delta

## ADDED Requirements

### Requirement: The network backend is optional
The chart SHALL install and run on a cluster without a network backend, which is its default.
With the backend disabled, the Compute API SHALL still serve regions and zones and SHALL answer
calls on networks, subnetworks, firewall rules and routers with status `UNIMPLEMENTED`, and the
platform's workloads SHALL hold no access rights on the backend's resource kinds.

#### Scenario: Installation without a network backend
- **WHEN** the chart is installed with default values on a cluster that has no network backend
- **THEN** all workloads become ready, projects and IAM work, and inserting a network answers
  HTTP 501 naming the missing backend

#### Scenario: Backend enabled but not installed
- **WHEN** the chart is installed with the backend enabled on a cluster where it is missing
- **THEN** the controller reports not-ready and its log names the missing resource kinds

### Requirement: Region, zone and network configuration through chart values
The chart SHALL take from its values the regions with their zones and auto mode ranges, the
address ranges reserved for the cluster, and the name of the external network used for NAT, and
SHALL reject at install time a configuration with no region, a zone listed twice, an invalid or
overlapping range, or the network backend enabled without any reserved range.

#### Scenario: Default values
- **WHEN** the chart is rendered with default values
- **THEN** the platform exposes region `us-central1` with zone `us-central1-a` and the auto mode
  range `10.128.0.0/20`

#### Scenario: Invalid configuration
- **WHEN** the chart is rendered with two regions sharing one auto mode range
- **THEN** rendering fails with a message naming the range

#### Scenario: Backend enabled without reserved ranges
- **WHEN** the chart is rendered with the network backend enabled and no reserved range
- **THEN** rendering fails with a message asking for the ranges of the cluster

### Requirement: Backend objects follow their platform resource
Everything the platform creates in the cluster for a network, subnetwork, firewall rule or router
SHALL be labelled with its project and resource, SHALL be removed when that resource or its
project is deleted, and SHALL never be adopted from, nor shared with, an object the platform did
not create for that same resource.

#### Scenario: Project deleted
- **WHEN** a project holding networking resources is deleted
- **THEN** no object carrying that project's label remains in the cluster

#### Scenario: Resource created again under the same name
- **WHEN** a network is deleted and a network of the same name is created in the same project
- **THEN** the new network uses backend objects of its own, and nothing attached to the earlier
  network is attached to it
