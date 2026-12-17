# Spec Delta

## MODIFIED Requirements

### Requirement: Dependent resources block deletion
The Compute API SHALL refuse to delete a network that still holds subnetworks it did not create
itself, firewall rules or routers, and a subnetwork that a Cloud NAT configuration names, that
hosts the gateway its network's NAT and external addresses go through, or that still has
workloads attached.

#### Scenario: Network with a firewall rule
- **WHEN** a caller deletes a network that a firewall rule belongs to
- **THEN** the API answers HTTP 400 with reason `resourceInUseByAnotherResource` and the network
  remains

#### Scenario: Project deletion
- **WHEN** a project holding networks, subnetworks, firewall rules and routers is deleted
- **THEN** all of them and everything the platform created in the cluster for them are removed

#### Scenario: Subnetwork hosting the gateway
- **WHEN** a caller deletes the subnetwork hosting the gateway of a network whose instances hold
  external IPs
- **THEN** the API answers HTTP 400 with reason `resourceInUseByAnotherResource` saying the
  subnetwork hosts the network's external gateway, and the subnetwork remains
