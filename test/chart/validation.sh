#!/usr/bin/env bash
# Checks that the chart refuses invalid region, zone, range, machine type, disk type and image
# configurations at render time, with a message that names the fault. Usage: validation.sh <chart directory>
set -euo pipefail

chart="${1:?usage: validation.sh <chart directory>}"

# expect_refusal <expected message fragment> <helm --set-json argument>
expect_refusal() {
  local expected="$1" override="$2" output
  if output="$(helm template check "${chart}" --namespace gcp-in-k8s \
    --set gateway.externalURL=https://cloud.example.test --set-json "${override}" 2>&1)"; then
    echo "chart validation: accepted ${override}" >&2
    return 1
  fi
  if [[ "${output}" != *"${expected}"* ]]; then
    echo "chart validation: ${override} was refused without saying \"${expected}\":" >&2
    echo "${output}" >&2
    return 1
  fi
}

region() {
  printf '{"name":"%s","zones":[%s],"autoSubnetCidr":"%s"}' "$1" "$2" "$3"
}

expect_refusal 'must name at least one region' 'compute.regions=[]'
expect_refusal 'region "r1" is listed twice' \
  "compute.regions=[$(region r1 '"r1-a"' 10.0.0.0/20),$(region r1 '"r1-b"' 10.1.0.0/20)]"
expect_refusal 'region "r1" has no zone' "compute.regions=[$(region r1 '' 10.0.0.0/20)]"
expect_refusal 'zone "r1-a" is listed twice' "compute.regions=[$(region r1 '"r1-a","r1-a"' 10.0.0.0/20)]"
expect_refusal 'must be named r1-<suffix>' "compute.regions=[$(region r1 '"r2-a"' 10.0.0.0/20)]"
expect_refusal 'is not an IPv4 range' "compute.regions=[$(region r1 '"r1-a"' nope)]"
expect_refusal 'has host bits set' "compute.regions=[$(region r1 '"r1-a"' 10.0.0.1/20)]"
expect_refusal 'must be between /8 and /29' "compute.regions=[$(region r1 '"r1-a"' 10.0.0.0/30)]"
expect_refusal 'autoSubnetCidr 10.0.0.0/20 overlaps 10.0.0.0/20' \
  "compute.regions=[$(region r1 '"r1-a"' 10.0.0.0/20),$(region r2 '"r2-a"' 10.0.0.0/20)]"
expect_refusal 'overlaps 10.128.0.0/9' 'compute.reservedRanges=["10.128.0.0/9"]'
expect_refusal 'is not an IPv4 range' 'compute.reservedRanges=["300.0.0.0/8"]'

expect_refusal 'compute.reservedRanges must name the ranges of the cluster' 'networkBackend.enabled=true'
expect_refusal 'compute.quotas.networks must be at least 1' 'compute.quotas.networks=0'

checksum="sha256:$(printf '0%.0s' {1..64})"

image() {
  printf '{"project":"debian-cloud","name":"%s","family":"debian-12","diskSizeGb":3,"url":"%s","checksum":"%s"}' "$1" "$2" "$3"
}

expect_refusal 'compute.quotas.disks must be at least 1' 'compute.quotas.disks=0'
expect_refusal 'compute.maxDiskSizeGb must be at least 1' 'compute.maxDiskSizeGb=0'
expect_refusal 'needs a checksum' "compute.images=[$(image img-a https://images.example.test/a.qcow2 '')]"
expect_refusal 'needs a checksum' "compute.images=[$(image img-a https://images.example.test/a.qcow2 md5:abcd)]"
expect_refusal 'the url must start with https://' "compute.images=[$(image img-a http://images.example.test/a.qcow2 "${checksum}")]"
expect_refusal 'image "img-a" of "debian-cloud" is listed twice' \
  "compute.images=[$(image img-a https://images.example.test/a.qcow2 "${checksum}"),$(image img-a https://images.example.test/b.qcow2 "${checksum}")]"
expect_refusal 'disk type "pd-standard" names no storageClass' 'compute.diskTypes=[{"name":"pd-standard"}]'
expect_refusal 'disk type "pd-ssd" is listed twice' \
  'compute.diskTypes=[{"name":"pd-ssd","storageClass":"a"},{"name":"pd-ssd","storageClass":"b"}]'
expect_refusal 'machine type "e2-micro" is listed twice' \
  'compute.machineTypes=[{"name":"e2-micro","guestCpus":2,"memoryMb":1024},{"name":"e2-micro","guestCpus":2,"memoryMb":1024}]'
expect_refusal 'compute.diskTypes must map at least one disk type' '{"computeBackend":{"enabled":true},"compute":{"diskTypes":[]}}'
expect_refusal 'compute.machineTypes must name at least one machine type' '{"computeBackend":{"enabled":true},"compute":{"machineTypes":[]}}'

echo "chart validation: every invalid configuration is refused"

# Without the network backend, which is the default, the workloads hold no access right on its kinds.
rights="$(helm template check "${chart}" --namespace gcp-in-k8s \
  --set gateway.externalURL=https://cloud.example.test --show-only templates/rbac.yaml)"
if grep --quiet --extended-regexp 'kubeovn\.io|k8s\.cni\.cncf\.io|computenetworks' <<<"${rights}"; then
  echo "chart validation: the default installation grants access rights on the network backend" >&2
  exit 1
fi
echo "chart validation: the default installation grants no access right on the network backend"

# With the backend, the controller changes backend objects by patch: the verb must be granted.
rights="$(helm template check "${chart}" --namespace gcp-in-k8s \
  --values "${chart}/ci/network-values.yaml" --show-only templates/rbac.yaml)"
backend_rights="$(grep --after-context=2 'kubeovn\.io' <<<"${rights}")"
if ! grep --quiet '"patch"' <<<"${backend_rights}"; then
  echo "chart validation: the controller may not patch the objects of the network backend" >&2
  exit 1
fi
echo "chart validation: with the network backend, the controller may patch its objects"

# Without the compute backend, which is the default, the workloads hold no access right on its
# kinds nor on claims.
rights="$(helm template check "${chart}" --namespace gcp-in-k8s \
  --set gateway.externalURL=https://cloud.example.test --show-only templates/rbac.yaml)"
if grep --quiet --extended-regexp 'cdi\.kubevirt\.io|persistentvolumeclaims|computedisks' <<<"${rights}"; then
  echo "chart validation: the default installation grants access rights on the compute backend" >&2
  exit 1
fi
echo "chart validation: the default installation grants no access right on the compute backend"

# With it, the controller creates, patches and deletes DataVolumes, grows claims without being
# able to create or delete them, and may clone the images of the platform namespace; the gateway
# only reads DataVolumes, and only there.
rights="$(helm template check "${chart}" --namespace gcp-in-k8s \
  --set gateway.externalURL=https://cloud.example.test --set computeBackend.enabled=true --show-only templates/rbac.yaml)"
expect_rule() {
  local what="$1" resources="$2" verbs="$3"
  local granted
  granted="$(grep --after-context=1 --fixed-strings "resources: ${resources}" <<<"${rights}" || true)"
  if ! grep --quiet --fixed-strings "verbs: ${verbs}" <<<"${granted}"; then
    echo "chart validation: with the compute backend, ${what}: expected ${resources} with ${verbs}" >&2
    exit 1
  fi
}
expect_rule "the controller drives DataVolumes" '["datavolumes"]' '["get", "list", "watch", "create", "patch", "delete"]'
expect_rule "the controller grows claims" '["persistentvolumeclaims"]' '["get", "list", "watch", "patch"]'
expect_rule "the controller may clone images" '["datavolumes/source"]' '["create"]'
expect_rule "the gateway reads the state of images" '["datavolumes"]' '["get"]'
expect_rule "the gateway stores disks" '["computedisks"]' '["get", "list", "create", "update", "delete"]'
if [[ "$(grep --count 'cdi\.kubevirt\.io' <<<"${rights}")" != 3 ]]; then
  echo "chart validation: with the compute backend, the chart grants more on CDI's kinds than the three rules checked" >&2
  exit 1
fi
echo "chart validation: with the compute backend, the workloads hold exactly the expected rights on its kinds"
