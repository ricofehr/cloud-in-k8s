# Proposal

## Why

Networks, firewall rules, Cloud NAT, images and disks are served: everything an instance is
made of, and nothing that runs. This change adds the instance itself, so that the unmodified
`gcloud` and Terraform Google provider create virtual machines that boot from the public images,
sit on the VPC networks and obey their firewall rules.

It is the second of three Compute changes. External addresses on instances come next: they need
the NAT gateway of a network to exist without a Cloud NAT, which is a rework of the networking
code and has its own dataplane to prove.

## What Changes

- **Instances**: zonal insert, get, list, aggregated list and delete; `start`, `stop` and
  `reset`; `setMetadata`, `setLabels` and `setTags`; `getSerialPortOutput`. An instance is a
  KubeVirt `VirtualMachine` in the project namespace, sized by its machine type.
- **Disks of an instance**: a boot disk created with the instance from an image
  (`initializeParams`) or an existing disk, and additional existing disks; `autoDelete`;
  **`attachDisk` and `detachDisk` on a running instance**. A disk reports the instances using it
  and cannot be deleted while attached.
- **Networking**: one interface on a subnetwork, with an internal address that the instance
  keeps for its whole life, chosen by the platform or by the caller (`networkIP`). The guest is
  configured by DHCP, which subnetworks now serve. The interface joins the security group of
  its network and of each of its **network tags**, so the firewall rules that have been stored
  since the networking change now apply to something. Outbound access goes through Cloud NAT.
- **Guest configuration**: the metadata keys `ssh-keys`, `startup-script` and `user-data` reach
  the guest through cloud-init (a NoCloud disk); a change applies at the next boot.
- **External addresses are not served yet**: an `accessConfig` is accepted and stored, and the
  instance reports no `natIP`. The default `gcloud compute instances create` therefore works.
- **Limits**: per-project quotas for instances and vCPUs.
- New predefined roles `roles/compute.instanceAdmin.v1` and `roles/compute.networkUser`; `owner`,
  `editor` and `viewer` gain the new permissions.
- Instances need **both backends and KubeVirt**: with the compute backend enabled the cluster
  must now run KubeVirt next to CDI, and instance calls answer `UNIMPLEMENTED` on an
  installation without a network backend.
- Verification: the real `gcloud` and OpenTofu against a simulated KubeVirt locally, plus a new
  CI job that installs Kube-OVN, Multus, CDI and KubeVirt on `kind`, boots a real virtual
  machine and proves, from its serial console and with probe pods, that it starts, runs its
  startup script, obeys firewall rules, stops, restarts, takes a disk while running and leaves
  nothing behind.

Out of scope, each a later change or a documented difference: external addresses and
`gcloud compute ssh` from outside the network (the next change); a metadata server, service
account tokens in the guest and OS Login; more than one interface, alias ranges and IP
forwarding; changing the machine type of an instance; instance templates and groups; snapshots
and machine images; GPUs, local SSDs, sole tenancy and live migration; Windows guests; shielded
and confidential instances; installing KubeVirt on the target cluster.

## Capabilities

### New Capabilities

- `instances`: virtual machine instances, their lifecycle, disks, network interface, tags,
  metadata and serial console.

### Modified Capabilities

- `vpc-networks`: a subnetwork serves DHCP to what attaches to it.
- `iam`: the predefined role catalogue gains the two instance roles.
- `platform-delivery`: KubeVirt is part of the compute backend; instance quotas and guest DNS
  servers are chart values.

## Impact

- Branch: `feat/compute-instances`.
- New code: `internal/domain/compute/instance.go` (model, validation, cloud-init rendering),
  `internal/application/compute/instances.go`, `internal/infrastructure/httpapi/computev1/instances.go`,
  the `ComputeInstance` kind in `internal/infrastructure/kube/apis/v1alpha1/`, a minimal typed
  mirror of KubeVirt's `VirtualMachine` and `VirtualMachineInstance` under
  `internal/infrastructure/kube/apis/kubevirt/`, `internal/infrastructure/kube/controller/instance.go`,
  `internal/infrastructure/kube/store/serial.go`, `internal/infrastructure/kube/kubetest/machines.go`
  (simulator), `test/e2e/instances/` (probe suite).
- Changed code: `internal/domain/compute/{resource,topology,disk}.go` (zonal references,
  quotas), `internal/domain/iam/roles.go`, `internal/application/compute/{service,disks}.go`,
  `internal/application/apptest/compute.go`, `computev1/{handler,routes}.go`,
  `kube/store/compute.go`, `kube/controller/{manager,subnetwork,disk}.go`, `kube/scheme.go`,
  `internal/wiring/`, `test/crds/`, `test/e2e/run.sh`, `test/e2e/terraform/main.tf`,
  `test/e2e/local_test.go`, `test/chart/validation.sh`, the Helm chart (one CRD, RBAC, values,
  configuration), `.github/workflows/ci.yml`, `Makefile`, `README.md`, `DEEP.md`,
  `docs/install.md`, `docs/services/{iam,compute-networking,compute-disks}.md`, new
  `docs/services/compute-instances.md`.
- No new Go module dependency: the KubeVirt kinds are mirrored with only the fields used, and
  the serial console is read with the Kubernetes client the binary already carries.
- Behaviour change for existing installations with the network backend: subnetworks start
  serving DHCP. Nothing attached to a subnetwork today asks for it.
- Cluster footprint once both backends are enabled: one more CustomResourceDefinition; per
  instance one `VirtualMachine`, its launcher pod, and one Secret holding its cloud-init data.
- Cluster prerequisites, owned by the repository that provisions the cluster: KubeVirt with
  declarative volume hotplug, next to CDI, and hardware virtualization on the worker nodes
  (software emulation works, slowly).
- Deploying to the target cluster is not part of this change.
