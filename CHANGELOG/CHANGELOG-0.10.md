# v0.10.1

## Changes by Kind

### Bug Fix

- Give the private services access spec its purpose, so the OpenSpec archive workflow succeeds

# v0.10.0

## Changes by Kind

### Improvement

- Add global addresses for VPC peering, checked against the network's subnetworks, the reserved ranges and the external network
- Add Service Networking v1 connections and operations, as gcloud and Terraform call them
- Peer one producer Kube-OVN VPC per connection with the network, with routes on both sides
