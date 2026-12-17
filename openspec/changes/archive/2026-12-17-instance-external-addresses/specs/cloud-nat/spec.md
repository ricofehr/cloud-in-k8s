# Spec Delta

## MODIFIED Requirements

### Requirement: Outbound access through NAT
Once a NAT configuration is in force, workloads on the subnetworks it covers that hold no external
IP of their own SHALL reach addresses outside the platform, their connections leaving from an
address the platform allocated to that NAT. The router status method SHALL report that address
under `natStatus[].autoAllocatedNatIps`.

#### Scenario: Workload reaches an outside address
- **WHEN** a NAT covers the subnetwork of a workload and the workload opens a connection to an
  address outside the platform
- **THEN** the connection succeeds and its source, seen from outside, is the NAT's address

#### Scenario: Allocated address is reported
- **WHEN** a caller requests the status of a router whose NAT is in force
- **THEN** the response names the NAT and the address its connections leave from

#### Scenario: Network without NAT
- **WHEN** a workload without an external IP on a network without NAT opens a connection to an
  outside address
- **THEN** the connection does not succeed

#### Scenario: NAT removed
- **WHEN** the NAT configuration is removed and the operation is done
- **THEN** new connections to outside addresses from workloads without an external IP do not
  succeed

#### Scenario: Instance with its own external IP
- **WHEN** a NAT covers the subnetwork of an instance that holds an external IP, and the instance
  opens a connection to an outside address
- **THEN** the connection leaves from the instance's external IP, not from the NAT's address

## ADDED Requirements

### Requirement: NAT and external addresses of a network coexist
Adding, removing or changing the NAT of a network SHALL NOT change the external IPs of its
instances nor interrupt their inbound access, and giving or taking an external IP from an
instance SHALL NOT change the NAT's address.

#### Scenario: NAT removed from a network with external addresses
- **WHEN** the NAT of a network is removed while an instance of that network holds an external IP
- **THEN** the instance keeps the same `natIP` and stays reachable through it as its firewall
  rules allow

#### Scenario: External address added next to a NAT
- **WHEN** an access configuration is added to an instance of a network whose NAT is in force
- **THEN** the router status reports the same NAT address as before
