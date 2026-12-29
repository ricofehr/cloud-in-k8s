# v0.8.0

## Changes by Kind

### Improvement

- Add regional static external addresses, held as Kube-OVN VIPs while reserved and as EIPs while in use
- Give instances ephemeral or static external IPs through access configurations, with addAccessConfig and deleteAccessConfig
- Run one NAT gateway per network, shared by Cloud NAT and external IPs, and migrate gateways owned by routers
- Add the staticAddresses and inUseAddresses quotas
