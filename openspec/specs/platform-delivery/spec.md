# platform-delivery Specification

## Purpose
Platform delivery covers how the platform's own components are installed on a Kubernetes cluster,
how the first administrator credential comes to exist, and how operators tell whether it is healthy.

## Requirements

### Requirement: Installation from a single Helm chart
The platform SHALL be installable on a conformant Kubernetes cluster from one Helm chart that
delivers its custom resource definitions, the gateway, the controllers and their access rights,
with the public hostname, image reference and exposure method set through chart values.

#### Scenario: Fresh install
- **WHEN** an operator installs the chart with a hostname value on an empty cluster
- **THEN** all workloads become ready and the gateway answers on that hostname

#### Scenario: Upgrade keeps state
- **WHEN** the chart is upgraded to a new version
- **THEN** existing projects, service accounts, keys and policies are still served

### Requirement: Bootstrap administrator
On first installation the platform SHALL create one administrator service account with
platform-wide owner rights and SHALL deliver its key file once, as a Kubernetes Secret in the
platform's namespace. Later installs and upgrades SHALL NOT create further administrator keys.

#### Scenario: First install
- **WHEN** the chart is installed for the first time
- **THEN** a Secret holds a key file with which `gcloud` can authenticate and create a project

#### Scenario: Re-running the bootstrap
- **WHEN** the chart is upgraded or the bootstrap runs again
- **THEN** no new administrator key is created and the existing one still works

### Requirement: Health reporting
The gateway and the controllers SHALL expose unauthenticated liveness and readiness endpoints,
and SHALL report not-ready while they cannot reach the cluster API.

#### Scenario: Datastore unreachable
- **WHEN** the gateway cannot reach the cluster API
- **THEN** its readiness endpoint fails and it is taken out of service

### Requirement: Horizontal scaling of the gateway
The gateway SHALL work correctly with several replicas behind one hostname, a token issued by one
replica being accepted by the others.

#### Scenario: Two replicas
- **WHEN** a token obtained through one replica is used on a call served by another
- **THEN** the call is authenticated

### Requirement: Least-privilege, hardened workloads
The platform's workloads SHALL run as non-root under the `restricted` Pod Security Standard and
with cluster access rights limited to the resource kinds they manage.

#### Scenario: Restricted namespace
- **WHEN** the chart is installed in a namespace enforcing the `restricted` Pod Security Standard
- **THEN** every pod is admitted and becomes ready

### Requirement: GitOps deployment example
The repository SHALL provide an example Argo CD Application that deploys the chart, free of any
environment-specific hostname, address or credential.

#### Scenario: Example manifest validity
- **WHEN** the example Application is validated against the Argo CD Application schema
- **THEN** it is valid and references the chart path in this repository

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
