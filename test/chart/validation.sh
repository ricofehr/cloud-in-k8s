#!/usr/bin/env bash
# Checks that the chart refuses invalid region, zone and range configurations at render time,
# with a message that names the fault. Usage: validation.sh <chart directory>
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
