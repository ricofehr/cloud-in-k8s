# v0.1.0

## Changes by Kind

### Improvement

- Add a gateway serving Google Cloud REST paths on Kubernetes: an OAuth token endpoint, Cloud Resource Manager v1 projects and IAM policies, and IAM v1 service accounts, keys and predefined roles
- Store every resource as a custom resource, turn each project into its own namespace, and create the platform administrator once with a bootstrap Job
- Ship a Helm chart, an example Argo CD Application and an end-to-end suite driving the real gcloud and Terraform Google provider
