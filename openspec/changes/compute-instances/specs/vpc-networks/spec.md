# Spec Delta

## ADDED Requirements

### Requirement: Subnetworks configure what attaches to them
A subnetwork SHALL serve DHCP to the workloads attached to it: each gets its own address, the
gateway of the subnetwork as the way to everything outside it, and the DNS servers of the
installation's configuration.

#### Scenario: Guest configured by DHCP
- **WHEN** an instance boots on subnetwork `sub-a` with range `10.10.0.0/24`
- **THEN** its interface gets the address the API reports, routes through `10.10.0.1` for
  everything outside its subnetwork, and the configured DNS servers, without any network
  configuration in its image

#### Scenario: Subnetwork created before this behaviour
- **WHEN** the platform is upgraded on an installation that already holds subnetworks
- **THEN** those subnetworks serve DHCP too, without being recreated
