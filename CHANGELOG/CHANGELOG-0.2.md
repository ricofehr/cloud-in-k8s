# v0.2.0

## Changes by Kind

### Improvement

- Add the compute service with regions and zones, VPC networks in custom and auto mode, subnetworks, firewall rules, and Cloud Routers with Cloud NAT
- Back networks with Kube-OVN in non-primary mode and Multus; the network backend is optional and off by default, networking calls then answer UNIMPLEMENTED
- Limit what one project can take: firewall rule size limits, per-project quotas, a bounded wait, and reserved ranges required with the backend
