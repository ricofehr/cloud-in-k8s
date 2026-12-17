# Third-party CRDs for tests

The network and compute backends of the platform are made of kinds that belong to other
projects. These manifests let the test API server (`envtest`) know them, so that the reconcilers
and the stores can be tested without a cluster running Kube-OVN, Multus, CDI and KubeVirt. Nothing here is installed by the
chart: on a real cluster the kinds come with the operators.

| File | Source | Version |
|---|---|---|
| `kubeovn.io_*.yaml` | `charts/kube-ovn-v2/crds/kube-ovn-crd.yaml` of [kubeovn/kube-ovn](https://github.com/kubeovn/kube-ovn) | `v1.17.2` |
| `k8s.cni.cncf.io_network-attachment-definitions.yaml` | `artifacts/networks-crd.yaml` of [k8snetworkplumbingwg/network-attachment-definition-client](https://github.com/k8snetworkplumbingwg/network-attachment-definition-client) | `v1.7.7` |
| `cdi.kubevirt.io_datavolumes.yaml` | the `datavolume` entry of `pkg/operator/resources/crds_generated.go` of [kubevirt/containerized-data-importer](https://github.com/kubevirt/containerized-data-importer) | `v1.67.0` |
| `kubevirt/kubevirt.io_virtualmachines.yaml`, `kubevirt/kubevirt.io_virtualmachineinstances.yaml` | the `virtualmachine` and `virtualmachineinstance` entries of `pkg/virt-operator/resource/generate/components/validations_generated.go` of [kubevirt/kubevirt](https://github.com/kubevirt/kubevirt) | `v1.10.0` |

The Kube-OVN file holds every CRD of the project; only the eight the platform drives are kept, one
per file, unmodified. `v1.17.2` is also the version the `network` CI job installs, and the one the
Go mirrors under `internal/infrastructure/kube/apis/kubeovn` were written against. To move to
another version, replace the files from the same paths at the new tag, set the version in
`.github/workflows/ci.yml`, and run `make test`: a mirrored field the new CRDs no longer define
fails there.

CDI ships its CRDs inside its operator, as strings in the Go file named above: the `DataVolume`
one is that string, unmodified. `v1.67.0` is also the version the `storage` CI job installs, and
the one the Go mirror under `internal/infrastructure/kube/apis/cdi` was written against.

KubeVirt publishes no manifest of these two CRDs either: its operator builds them at run time, in
`components/crds.go`, around the schemas of the Go file named above. Each file here is that
schema, unmodified, under the group, names, scope, printer columns and subresources that
`NewVirtualMachineCrd` and `NewVirtualMachineInstanceCrd` give it, with the one version `v1`:
a `VirtualMachine` has a status subresource and a `VirtualMachineInstance` has none. `v1.10.0`
is also the version the `instances` CI job installs, and the one the Go mirrors under
`internal/infrastructure/kube/apis/kubevirt` were written against. They sit in
a directory of their own so that a test can start an API server that has both backends and no
KubeVirt, as a cluster on which the controller must refuse to serve instances.
