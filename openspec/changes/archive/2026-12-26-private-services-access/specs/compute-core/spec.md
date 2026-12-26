## ADDED Requirements

### Requirement: Global internal address quota
The Compute API SHALL refuse the creation of a global internal address that would take a project
past the installation's quota of global internal addresses, which defaults to 10 per project,
with HTTP 429, status `RESOURCE_EXHAUSTED` and reason `quotaExceeded`.

#### Scenario: Global internal address quota reached
- **WHEN** a project holds 10 global addresses on an installation with the default quota and a
  caller inserts one more
- **THEN** the API answers HTTP 429 with reason `quotaExceeded` and creates nothing

#### Scenario: Quota is per project
- **WHEN** one project holds its quota of global addresses
- **THEN** another project can still insert global addresses
