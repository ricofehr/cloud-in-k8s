# Spec Delta

## ADDED Requirements

### Requirement: Image project ids are reserved
The Resource Manager API SHALL refuse to create a project whose id is the id of an image project
of the installation.

#### Scenario: Project named like an image project
- **WHEN** a permitted caller creates project `debian-cloud` on an installation whose catalogue
  holds images in `debian-cloud`
- **THEN** the API answers HTTP 400 and creates nothing
