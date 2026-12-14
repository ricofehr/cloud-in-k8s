# Spec Delta

## ADDED Requirements

### Requirement: Chart published as an OCI artifact
The pipeline SHALL publish the chart as an OCI artifact for every commit of the default branch
whose checks passed, under a version derived from that commit and an application version equal
to the commit, so that installing a chart version without naming an image tag runs the image
built from the same commit.

#### Scenario: Installing a published chart
- **WHEN** the chart version of a commit is installed from the registry without an image tag
- **THEN** the gateway, the controller and the bootstrap run the image built from that commit

#### Scenario: Packaged chart checked before publishing
- **WHEN** a pull request changes how the chart is packaged or how it names its image
- **THEN** the pipeline fails if the packaged chart does not render the commit as image tag

#### Scenario: Chart in git
- **WHEN** the chart is installed from a checkout, as before
- **THEN** it installs as before, and the image tag has to be given
