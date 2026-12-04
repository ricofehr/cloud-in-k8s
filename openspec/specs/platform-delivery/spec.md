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
