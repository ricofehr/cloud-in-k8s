# v0.5.0

## Changes by Kind

### Improvement

- Add Compute Engine instances as KubeVirt VirtualMachines: create, start, stop, reset, delete, metadata, labels, tags, disk attach and detach, and serial port output
- Give each instance an interface on its subnetwork with a stable internal address, and apply firewall rules through per-network and per-tag security groups
- Turn ssh-keys, startup-script and user-data metadata into cloud-init run at every boot
- Limit instances and vCPUs per project, and keep the controller's rights on Secrets and pods inside project namespaces through an admission policy
