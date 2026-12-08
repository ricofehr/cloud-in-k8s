# Spec Delta

## ADDED Requirements

### Requirement: Instances need both backends
The Compute API SHALL serve instances only on an installation with both the compute backend and
the network backend enabled, and SHALL otherwise answer instance calls with status
`UNIMPLEMENTED` naming the backend that is missing, while disks, images and networks keep being
served by the backend that is there.

#### Scenario: Compute backend without network backend
- **WHEN** a caller inserts an instance on an installation with only the compute backend
- **THEN** the API answers HTTP 501 naming the network backend, and inserting a disk still works

#### Scenario: No virtual machine rights without both backends
- **WHEN** the chart is rendered with only one of the two backends enabled
- **THEN** no role it creates names a resource kind of KubeVirt, nor pods or their logs, nor
  Secrets outside the platform namespace

### Requirement: Rights for instances stay in project namespaces
With both backends enabled, the controller SHALL hold its rights on Secrets, and its right to
change pods, in project namespaces only, the gateway SHALL hold its right to read pod logs in
project namespaces only, and the controller SHALL NOT be able to extend either to another
namespace, another account or another role. The controller SHALL make again a binding of
those rights that is removed from the namespace of a project that is not being deleted.

#### Scenario: Secret outside a project namespace
- **WHEN** the controller's identity creates or reads a Secret in the platform namespace or in
  `kube-system`, or lists the Secrets of a project namespace
- **THEN** the cluster refuses

#### Scenario: Binding outside a project namespace
- **WHEN** the controller's identity binds its project role in a namespace that is not a
  project's, binds it to another account, or binds another role
- **THEN** the cluster refuses

#### Scenario: Pod log outside a project namespace
- **WHEN** the gateway's identity reads the log of a pod of the platform namespace or of
  `kube-system`, or lists the pods of a project namespace
- **THEN** the cluster refuses

#### Scenario: Project namespace
- **WHEN** a project is created on an installation that serves instances
- **THEN** the rights the controller needs to run instances there are bound to it in the
  namespace of that project before the project is ready, and an instance created before the
  cluster applies them waits for them: its creation does not fail

#### Scenario: Binding removed from a project namespace
- **WHEN** the binding of the controller's rights is deleted from the namespace of a project
  that is not being deleted
- **THEN** the controller makes it again

### Requirement: KubeVirt is part of the compute backend when instances are served
With both backends enabled, the controller SHALL refuse to start on a cluster that lacks the
virtual machine kinds, naming them.

#### Scenario: Both backends enabled without KubeVirt
- **WHEN** the chart is installed with both backends enabled on a cluster without KubeVirt
- **THEN** the controller reports not-ready and its log names the missing resource kinds

### Requirement: Instance configuration through chart values
The chart SHALL take from its values the quotas of instances and vCPUs per project and the DNS
servers handed to instances, and SHALL reject at install time a DNS server that is not an IPv4
address.

#### Scenario: Default values
- **WHEN** the chart is rendered with default values
- **THEN** a project may hold 20 instances and 24 vCPUs, and instances are handed two public DNS
  servers

#### Scenario: Invalid DNS server
- **WHEN** the chart is rendered with a DNS server written as a host name
- **THEN** rendering fails with a message naming the value
