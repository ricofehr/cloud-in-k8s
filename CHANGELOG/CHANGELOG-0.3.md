# v0.3.1

## Changes by Kind

### Bug Fix

- Attach the Cloud NAT gateway to its tenant subnetwork when Kube-OVN runs next to another CNI, so Cloud NAT becomes ready
- Accept PRIMARY_IP_RANGE next to ALL_IP_RANGES in a NAT subnetwork list, as gcloud compute routers nats update sends, and refuse a subnetwork listed twice

# v0.3.0

## Changes by Kind

### Improvement

- Serve the batch endpoint in Google's multipart/mixed format for every service, so gcloud commands naming several resources work
- Describe every method and the permissions it needs at /openapi.json, rendered by Swagger UI at /swagger
- Add a gcloud example per service to the README, and DEEP.md with each service's REST paths, the design and the code map
