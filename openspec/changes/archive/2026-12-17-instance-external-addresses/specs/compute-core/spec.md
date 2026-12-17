# Spec Delta

## MODIFIED Requirements

### Requirement: Project quotas
The Compute API SHALL refuse the creation of a network, subnetwork, firewall rule, router, disk or
static address that would take a project past the installation's quota for that kind, which
defaults to 15 networks, 100 subnetworks, 200 firewall rules, 10 routers, 100 disks and 8 static
addresses per project. It SHALL also refuse the creation or resize of a disk that would take the
total size of a project's disks past the installation's quota, which defaults to 500 GB.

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

#### Scenario: Static address quota reached
- **WHEN** a project holds 8 static addresses on an installation with the default quota and a
  caller inserts one more
- **THEN** the API answers HTTP 429 with reason `quotaExceeded` and creates nothing

#### Scenario: Static addresses reserved at the same moment
- **WHEN** several addresses are inserted at the same moment in a project that has room for one
- **THEN** one gets an IP, and the operations of the others end with an `error` naming the quota,
  without an IP having been held for them
