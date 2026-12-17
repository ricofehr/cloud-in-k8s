# Spec Delta

## MODIFIED Requirements

### Requirement: Region, zone and network configuration through chart values
The chart SHALL take from its values the regions with their zones and auto mode ranges, the
address ranges reserved for the cluster, and the name of the external network used for NAT and
external addresses, and SHALL reject at install time a configuration with no region, a zone
listed twice, an invalid or overlapping range, or the network backend enabled without any
reserved range.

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
Everything the platform creates in the cluster for a network, subnetwork, firewall rule, router
or address SHALL be labelled with its project and resource, SHALL be removed when that resource
or its project is deleted, and SHALL never be adopted from, nor shared with, an object the
platform did not create for that same resource.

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

### Requirement: Instance configuration through chart values
The chart SHALL take from its values the quotas of instances, vCPUs, static addresses and
external addresses in use per project and the DNS servers handed to instances, and SHALL reject
at install time a DNS server that is not an IPv4 address.

#### Scenario: Default values
- **WHEN** the chart is rendered with default values
- **THEN** a project may hold 20 instances, 24 vCPUs, 8 static addresses and 8 external addresses
  in use, and instances are handed two public DNS servers

#### Scenario: Invalid DNS server
- **WHEN** the chart is rendered with a DNS server written as a host name
- **THEN** rendering fails with a message naming the value

## ADDED Requirements

### Requirement: Existing Cloud NATs move to their network's gateway at upgrade
On the first upgrade to this version, the controller SHALL replace the gateway of every existing
Cloud NAT by its network's, without a call from the user, after which the NAT SHALL be in force
again with a newly allocated address reported by the router status.

#### Scenario: Upgrade with a NAT in force
- **WHEN** the platform is upgraded on an installation holding a router whose NAT is in force
- **THEN** the router becomes ready again with a NAT address, workloads it covers reach outside
  addresses again, and no gateway owned by the router remains
