#!/usr/bin/env bash
# Checks that the chart refuses invalid region, zone, range, machine type, disk type, image and DNS
# configurations at render time, with a message that names the fault. Usage: validation.sh <chart directory>
set -euo pipefail

chart="${1:?usage: validation.sh <chart directory>}"

# expect_refusal <expected message fragment> <helm --set-json argument>
expect_refusal() {
  local expected="$1" override="$2" output
  if output="$(helm template check "${chart}" --namespace cloud-in-k8s \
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
expect_refusal 'compute.quotas.instances must be at least 1' 'compute.quotas.instances=0'
expect_refusal 'compute.quotas.staticAddresses must be at least 1' 'compute.quotas.staticAddresses=0'
expect_refusal 'compute.quotas.inUseAddresses must be at least 1' 'compute.quotas.inUseAddresses=0'
expect_refusal 'compute.quotas.globalInternalAddresses must be at least 1' 'compute.quotas.globalInternalAddresses=0'
expect_refusal 'networkBackend.peeringEndpointRange 10.0.0.0/24 must be a block of 169.254.0.0/16' 'networkBackend.peeringEndpointRange="10.0.0.0/24"'
expect_refusal 'networkBackend.peeringEndpointRange 169.254.128.0/25 must be a block of 169.254.0.0/16' 'networkBackend.peeringEndpointRange="169.254.128.0/25"'
expect_refusal 'compute.dnsServers: "dns.example.test" is not an IPv4 address' 'compute.dnsServers=["dns.example.test"]'
expect_refusal 'compute.dnsServers: "1.2.3.256" is not an IPv4 address' 'compute.dnsServers=["1.2.3.256"]'
expect_refusal 'compute.dnsServers must name at least one DNS server' 'compute.dnsServers=[]'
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

readonly MAPPING='{"google.subject":"assertion.sub"}'
readonly POOLS_PATH='iam.googleapis.com/locations/global/workforcePools'

# provider <id> <issuer> <attribute mapping>: a declared provider, the issuer left out when empty.
provider() {
  local issuer=""
  if [[ -n "$2" ]]; then
    issuer="$(printf '"issuerUri":"%s",' "$2")"
  fi
  printf '{"id":"%s",%s"clientId":"cloud-portal","attributeMapping":%s}' "$1" "${issuer}" "$3"
}

# federation <pools> [<administrators>]: values declaring workforce pools and administrators.
federation() {
  printf '{"federation":{"workforcePools":[%s],"administrators":[%s]}}' "$1" "${2:-}"
}

# pool <id> <providers> [<extra fields>]: a declared pool.
pool() {
  printf '{"id":"%s",%s"providers":[%s]}' "$1" "${3:-}" "$2"
}

valid_provider="$(provider corp-idp https://idp.example.com/realms/cloud "${MAPPING}")"
expect_refusal 'organization.id "org" must be 1 to 19 digits' 'organization.id="org"'
expect_refusal 'federation.allowedIssuers: issuer "http://idp.example.com" must be an https URL' \
  'federation.allowedIssuers=["http://idp.example.com"]'
expect_refusal 'pool "people": provider "corp-idp": issuerUri is required' \
  "$(federation "$(pool people "$(provider corp-idp '' "${MAPPING}")")")"
expect_refusal 'pool "people": provider "corp-idp": issuerUri: issuer "http://idp.example.com" must be an https URL' \
  "$(federation "$(pool people "$(provider corp-idp http://idp.example.com "${MAPPING}")")")"
expect_refusal 'pool "people": provider "corp-idp": attributeMapping must map google.subject' \
  "$(federation "$(pool people "$(provider corp-idp https://idp.example.com '{"google.groups":"assertion.groups"}')")")"
expect_refusal 'pool "people": provider "corp-idp": attributeMapping "google.subject" = "assertion.sub.lowerAscii()"' \
  "$(federation "$(pool people "$(provider corp-idp https://idp.example.com '{"google.subject":"assertion.sub.lowerAscii()"}')")")"
expect_refusal 'pool "people": provider "corp-idp": attributeMapping key "google.posix_username" is not supported' \
  "$(federation "$(pool people "$(provider corp-idp https://idp.example.com '{"google.subject":"assertion.sub","google.posix_username":"assertion.uid"}')")")"
expect_refusal 'pool "people": provider "corp-idp": clientId is required' \
  '{"federation":{"workforcePools":[{"id":"people","providers":[{"id":"corp-idp","issuerUri":"https://idp.example.com","attributeMapping":{"google.subject":"assertion.sub"}}]}]}}'
expect_refusal 'pool "ppl": id must be 6 to 63' "$(federation "$(pool ppl "${valid_provider}")")"
expect_refusal 'pool "gcp-people": id must be 6 to 63' "$(federation "$(pool gcp-people "${valid_provider}")")"
expect_refusal 'pool "people": provider "x": id must be 4 to 32' \
  "$(federation "$(pool people "$(provider x https://idp.example.com "${MAPPING}")")")"
expect_refusal 'pool "people" is listed twice' \
  "$(federation "$(pool people "${valid_provider}"),$(pool people "${valid_provider}")")"
expect_refusal 'pool "people": provider "corp-idp" is listed twice' \
  "$(federation "$(pool people "${valid_provider},${valid_provider}")")"
expect_refusal 'pool "people": sessionDuration 60s must be between 900s and 43200s' \
  "$(federation "$(pool people "${valid_provider}" '"sessionDuration":"60s",')")"
expect_refusal 'pool "people": sessionDuration "1h" must be a number of seconds' \
  "$(federation "$(pool people "${valid_provider}" '"sessionDuration":"1h",')")"
expect_refusal "\"principal://${POOLS_PATH}/partners/subject/alice\" names workforce pool \"partners\", which federation.workforcePools does not declare" \
  "$(federation "$(pool people "${valid_provider}")" "\"principal://${POOLS_PATH}/partners/subject/alice\"")"
expect_refusal '"user:alice@example.com" is not a principal:// or principalSet:// workforce member' \
  "$(federation "$(pool people "${valid_provider}")" '"user:alice@example.com"')"
expect_refusal "\"principalSet://${POOLS_PATH}/people/team/admins\" is not a principal:// or principalSet:// workforce member" \
  "$(federation "$(pool people "${valid_provider}")" "\"principalSet://${POOLS_PATH}/people/team/admins\"")"
# Administrators follow the member grammar of the API, so that what the chart accepts the
# bootstrap accepts too.
long_subject="$(printf 'a%.0s' {1..128})"
long_value="$(printf 'a%.0s' {1..2049})"
for member in \
  "principal://${POOLS_PATH}/people/subject/${long_subject}" \
  "principal://${POOLS_PATH}/people/subject/al\\u0007ice" \
  "principal://${POOLS_PATH}/people/group/admins" \
  "principalSet://${POOLS_PATH}/people/group/ad\\tmins" \
  "principalSet://${POOLS_PATH}/people/group/${long_value}" \
  "principalSet://${POOLS_PATH}/people/attribute.Team/core" \
  "principalSet://${POOLS_PATH}/people/attribute.team/${long_value}" \
  "principalSet://${POOLS_PATH}/people/attribute.team/" \
  "principalSet://${POOLS_PATH}/people/subject/alice" \
  "principalSet://${POOLS_PATH}/people/**"; do
  expect_refusal 'is not a principal:// or principalSet:// workforce member' \
    "$(federation "$(pool people "${valid_provider}")" "\"${member}\"")"
done
# A misspelt key under organization or federation would leave a declaration empty, which the
# bootstrap would apply by deleting: the values schema refuses it, naming the key.
expect_refusal "at '/federation': additional properties 'workforcepools' not allowed" 'federation.workforcepools=[]'
expect_refusal "at '/federation': additional properties 'administrator' not allowed" \
  "{\"federation\":{\"administrator\":[\"principalSet://${POOLS_PATH}/people/group/admins\"]}}"
expect_refusal "at '/federation/workforcePools/0': additional properties 'provider' not allowed" \
  "$(federation "$(pool people "${valid_provider}" "\"provider\":[${valid_provider}],")")"
expect_refusal "at '/federation/workforcePools/0/providers/0': additional properties 'jwksjson' not allowed" \
  "$(federation "$(pool people '{"id":"corp-idp","issuerUri":"https://idp.example.com","clientId":"cloud-portal","attributeMapping":{"google.subject":"assertion.sub"},"jwksjson":"{}"}')")"
expect_refusal "at '/organization': additional properties 'Id' not allowed" 'organization.Id="1"'
expect_refusal 'they need bootstrap.enabled' \
  "{\"bootstrap\":{\"enabled\":false},\"federation\":{\"workforcePools\":[$(pool people "${valid_provider}")]}}"

echo "chart validation: every invalid configuration is refused"

# Every valid member form is accepted.
accepted_members="\"principal://${POOLS_PATH}/people/subject/alice/with/slashes\",\"principalSet://${POOLS_PATH}/people/group/admins\""
accepted_members+=",\"principalSet://${POOLS_PATH}/people/attribute.team/core\",\"principalSet://${POOLS_PATH}/people/*\""
helm template check "${chart}" --namespace cloud-in-k8s --set gateway.externalURL=https://cloud.example.test \
  --set-json "$(federation "$(pool people "${valid_provider}")" "${accepted_members}")" >/dev/null

# A release installed before federation and upgraded with --reuse-values has neither the
# organization nor the federation values: the chart still renders, and the configuration states
# an empty federation section, which the bootstrap requires.
reused="$(helm template check "${chart}" --namespace cloud-in-k8s --set gateway.externalURL=https://cloud.example.test \
  --set organization=null --set federation=null --show-only templates/config.yaml)"
if [[ "${reused}" != *'\"federation\":{\"administrators\":[],\"allowedIssuers\":[],\"workforcePools\":[]}'* ]]; then
  echo "chart validation: without the organization and federation values, the configuration states no empty federation section:" >&2
  echo "${reused}" >&2
  exit 1
fi
echo "chart validation: values reused from a release installed before federation still render"

# Without the network backend, which is the default, the workloads hold no access right on its kinds.
rights="$(helm template check "${chart}" --namespace cloud-in-k8s \
  --set gateway.externalURL=https://cloud.example.test --show-only templates/rbac.yaml)"
if grep --quiet --extended-regexp 'kubeovn\.io|k8s\.cni\.cncf\.io|computenetworks' <<<"${rights}"; then
  echo "chart validation: the default installation grants access rights on the network backend" >&2
  exit 1
fi
echo "chart validation: the default installation grants no access right on the network backend"

# With the backend, the controller changes backend objects by patch: the verb must be granted.
rights="$(helm template check "${chart}" --namespace cloud-in-k8s \
  --values "${chart}/ci/network-values.yaml" --show-only templates/rbac.yaml)"
backend_rights="$(grep --after-context=2 'kubeovn\.io' <<<"${rights}")"
if ! grep --quiet '"patch"' <<<"${backend_rights}"; then
  echo "chart validation: the controller may not patch the objects of the network backend" >&2
  exit 1
fi
echo "chart validation: with the network backend, the controller may patch its objects"
for kind in iptables-fip-rules vips iptables-eips/status computeaddresses computeinstances computeglobaladdresses \
  servicenetworkingconnections/finalizers producersubnetworks/status; do
  if ! grep --quiet "\"${kind}\"" <<<"${rights}"; then
    echo "chart validation: with the network backend, the controller is not granted ${kind}" >&2
    exit 1
  fi
done
echo "chart validation: with the network backend, the controller manages floating IPs, VIPs, addresses and private services access, and reads instances"

# Without the compute backend, which is the default, the workloads hold no access right on its
# kinds nor on claims.
rights="$(helm template check "${chart}" --namespace cloud-in-k8s \
  --set gateway.externalURL=https://cloud.example.test --show-only templates/rbac.yaml)"
if grep --quiet --extended-regexp 'cdi\.kubevirt\.io|persistentvolumeclaims|computedisks' <<<"${rights}"; then
  echo "chart validation: the default installation grants access rights on the compute backend" >&2
  exit 1
fi
echo "chart validation: the default installation grants no access right on the compute backend"

# Without the SQL backend, which is the default, the workloads hold no access right on its kinds.
rights="$(helm template check "${chart}" --namespace cloud-in-k8s \
  --set gateway.externalURL=https://cloud.example.test --show-only templates/rbac.yaml)"
if grep --quiet --extended-regexp 'sql|cnpg' <<<"${rights}"; then
  echo "chart validation: the default installation grants access rights on the SQL backend" >&2
  exit 1
fi
echo "chart validation: the default installation grants no access right on the SQL backend"

# With it, the gateway stores instances, databases and users.
rights="$(helm template check "${chart}" --namespace cloud-in-k8s \
  --values "${chart}/ci/sql-values.yaml" --show-only templates/rbac.yaml)"
if ! grep --quiet --fixed-strings 'resources: ["sqlinstances", "sqldatabases", "sqlusers", "sqlbackupruns"]' <<<"${rights}"; then
  echo "chart validation: with the SQL backend, the gateway is not granted the SQL kinds" >&2
  exit 1
fi
echo "chart validation: with the SQL backend, the gateway stores instances, databases, users and backup runs"

# With it, the controller creates, patches and deletes DataVolumes, grows claims without being
# able to create or delete them, and may clone the images of the platform namespace; the gateway
# only reads DataVolumes, and only there.
rights="$(helm template check "${chart}" --namespace cloud-in-k8s \
  --set gateway.externalURL=https://cloud.example.test --set computeBackend.enabled=true --show-only templates/rbac.yaml)"
expect_rule() {
  local what="$1" resources="$2" verbs="$3"
  local granted
  granted="$(grep --after-context=1 --fixed-strings "resources: ${resources}" <<<"${rights}" || true)"
  if ! grep --quiet --fixed-strings "verbs: ${verbs}" <<<"${granted}"; then
    echo "chart validation: ${what}: expected ${resources} with ${verbs}" >&2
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

# With it, the controller reconciles the SQL kinds without watching CloudNativePG's, and holds
# its rights on those, on Secrets, Deployments, network policies, pods and volume claims in a role the chart
# binds nowhere: the controller binds it to itself in project namespaces, and an admission policy
# holds it to that.
rights="$(helm template check "${chart}" --namespace cloud-in-k8s \
  --values "${chart}/ci/sql-values.yaml" --show-only templates/rbac.yaml)"
expect_rule "the controller reconciles SQL resources" '["sqlinstances", "sqldatabases", "sqlusers", "sqlbackupruns"]' '["get", "list", "watch", "update"]'
expect_rule "the controller writes the status of SQL resources" '["sqlinstances/status", "sqldatabases/status", "sqlusers/status", "sqlbackupruns/status"]' '["update"]'
expect_rule "the controller releases SQL resources" '["sqlinstances/finalizers", "sqldatabases/finalizers", "sqlusers/finalizers", "sqlbackupruns/finalizers"]' '["update"]'
expect_rule "the controller gives a clone the users of its source" '["sqlusers"]' '["create"]'
expect_rule "the controller removes clones it cannot recover and runs the store no longer holds" '["sqlinstances", "sqlbackupruns"]' '["delete"]'
expect_rule "the controller binds its rights in project namespaces" '["rolebindings"]' '["get", "list", "watch", "create"]'
expect_rule "the controller takes private blocks for instances" '["producersubnetworks"]' '["create"]'
sql_role="$(sed -n '/^kind: ClusterRole$/,/^---$/p' <<<"${rights}" | sed -n '/name: check-sql-workloads/,/^---$/p')"
sql_controller_role="$(sed -n '/^kind: ClusterRole$/,/^---$/p' <<<"${rights}" | sed -n '/name: check-controller$/,/^---$/p')"
for kind in '"clusters", "databases", "backups", "scheduledbackups"' '"secrets"' '"pods", "persistentvolumeclaims"' '"deployments"' '"networkpolicies"'; do
  if ! grep --quiet --fixed-strings "${kind}" <<<"${sql_role}"; then
    echo "chart validation: the project role of the SQL backend lacks ${kind}" >&2
    exit 1
  fi
  if grep --quiet --fixed-strings "${kind}" <<<"${sql_controller_role}"; then
    echo "chart validation: the controller holds its rights on ${kind} in every namespace, rather than in project namespaces only" >&2
    exit 1
  fi
done
if grep --quiet --fixed-strings '"watch"' <<<"${sql_role}"; then
  echo "chart validation: the project role of the SQL backend may watch" >&2
  exit 1
fi
if grep --quiet --extended-regexp 'sql-workloads' <<<"$(grep --after-context=12 --extended-regexp '^kind: (Cluster)?RoleBinding$' <<<"${rights}")"; then
  echo "chart validation: the chart binds the SQL role of project namespaces itself" >&2
  exit 1
fi
if ! grep --quiet --fixed-strings 'object.roleRef.name == "check-sql-workloads" && object.subjects[0].name == "check-controller"' <<<"${rights}" ||
  ! grep --quiet --fixed-strings 'kind: ValidatingAdmissionPolicy' <<<"${rights}"; then
  echo "chart validation: with the SQL backend, the admission policy does not allow the controller to bind the SQL role" >&2
  exit 1
fi
if grep --quiet --extended-regexp 'instance-(workloads|console)' <<<"${rights}"; then
  echo "chart validation: with the SQL backend only, the chart renders the roles of instances" >&2
  exit 1
fi
controller="$(helm template check "${chart}" --namespace cloud-in-k8s --values "${chart}/ci/sql-values.yaml" --show-only templates/controller.yaml)"
if ! grep --quiet --fixed-strings -- '--project-grant=check-sql-workloads=check-controller' <<<"${controller}"; then
  echo "chart validation: with the SQL backend, the controller is not told to bind its SQL role" >&2
  exit 1
fi
if ! grep --quiet --fixed-strings -- '--self-image=ghcr.io/ricofehr/cloud-in-k8s:' <<<"${controller}" ||
  ! grep --quiet --fixed-strings -- '--self-image-pull-policy=IfNotPresent' <<<"${controller}"; then
  echo "chart validation: with the SQL backend, the controller is not told the image of the front proxies" >&2
  exit 1
fi
echo "chart validation: with the SQL backend, the controller holds its SQL rights in project namespaces only"

# Without a backup store the platform holds no right on the Barman Cloud plugin's kinds nor on the
# credentials of a store. With one, the controller reads those credentials by name in its own
# namespace, holds the ObjectStore kind in project namespaces only, and the gateway, which lists
# the backups the schedule made, holds its right on them there too.
if grep --quiet --extended-regexp 'barmancloud|objectstores|credentials of the backup store' <<<"${rights}"; then
  echo "chart validation: without a backup store, the chart grants rights on backups' storage" >&2
  exit 1
fi
rights="$(helm template check "${chart}" --namespace cloud-in-k8s \
  --values "${chart}/ci/sql-backup-values.yaml" --show-only templates/rbac.yaml)"
sql_role="$(sed -n '/^kind: ClusterRole$/,/^---$/p' <<<"${rights}" | sed -n '/name: check-sql-workloads/,/^---$/p')"
sql_controller_role="$(sed -n '/^kind: ClusterRole$/,/^---$/p' <<<"${rights}" | sed -n '/name: check-controller$/,/^---$/p')"
backups_role="$(sed -n '/^kind: ClusterRole$/,/^---$/p' <<<"${rights}" | sed -n '/name: check-sql-backups/,/^---$/p')"
if ! grep --quiet --fixed-strings '"objectstores"' <<<"${sql_role}" || grep --quiet --fixed-strings 'objectstores' <<<"${sql_controller_role}"; then
  echo "chart validation: the ObjectStores of the backup store are not held in project namespaces only" >&2
  exit 1
fi
if ! grep --quiet --fixed-strings 'resourceNames: ["sql-backup-credentials"]' <<<"${rights}"; then
  echo "chart validation: the controller is not granted the credentials of the backup store by name" >&2
  exit 1
fi
if ! grep --quiet --fixed-strings '"backups"' <<<"${backups_role}" || grep --quiet --fixed-strings '"watch"' <<<"${backups_role}"; then
  echo "chart validation: the gateway role on backups is missing, or may watch" >&2
  exit 1
fi
if ! grep --quiet --fixed-strings 'object.roleRef.name == "check-sql-backups" && object.subjects[0].name == "check-gateway"' <<<"${rights}"; then
  echo "chart validation: the admission policy does not allow the controller to bind the gateway's backup role" >&2
  exit 1
fi
controller="$(helm template check "${chart}" --namespace cloud-in-k8s --values "${chart}/ci/sql-backup-values.yaml" --show-only templates/controller.yaml)"
if ! grep --quiet --fixed-strings -- '--project-grant=check-sql-backups=check-gateway' <<<"${controller}"; then
  echo "chart validation: the controller is not told to bind the gateway's backup role in project namespaces" >&2
  exit 1
fi
configured="$(helm template check "${chart}" --namespace cloud-in-k8s --values "${chart}/ci/sql-backup-values.yaml" --show-only templates/config.yaml)"
for expected in 'bucket\":\"sql-backups\"' 'credentialsSecret\":\"sql-backup-credentials\"' 'region\":\"eu-test-1\"' 'egressCIDRs\":[\"192.0.2.0/24\"]'; do
  if [[ "${configured}" != *"${expected}"* ]]; then
    echo "chart validation: the backup store does not reach the configuration file: missing ${expected}" >&2
    exit 1
  fi
done
echo "chart validation: with a backup store, the SQL rights on it are held where they should be and it reaches the configuration file"

# Without the network backend no instance has a private address, so the controller holds no
# right on producer subnetworks.
rights="$(helm template check "${chart}" --namespace cloud-in-k8s \
  --set gateway.externalURL=https://cloud.example.test --set sqlBackend.enabled=true --show-only templates/rbac.yaml)"
if grep --quiet --fixed-strings 'producersubnetworks' <<<"${rights}"; then
  echo "chart validation: with the SQL backend only, the controller holds rights on producer subnetworks" >&2
  exit 1
fi
echo "chart validation: with the SQL backend only, the controller holds no right on producer subnetworks"

# The installation's own choices reach the configuration file, which the binary reads.
configured="$(helm template check "${chart}" --namespace cloud-in-k8s --values "${chart}/ci/sql-values.yaml" \
  --set sql.storageClass=fast --set sql.cnpgNamespace=databases --show-only templates/config.yaml)"
for expected in 'cnpgNamespace\":\"databases\"' 'storageClass\":\"fast\"' 'image\":\"ghcr.io/cloudnative-pg/postgresql:17-standard-trixie@sha256:'; do
  if [[ "${configured}" != *"${expected}"* ]]; then
    echo "chart validation: the SQL settings do not reach the configuration file: missing ${expected}" >&2
    exit 1
  fi
done
echo "chart validation: the SQL storage class, operator namespace and images reach the configuration file"

# With the SQL backend, the chart refuses an image without a digest, a version, a tier or a flag
# listed twice, and a namespace that is not one.
expect_sql_refusal() {
  local expected="$1" override="$2" output
  if output="$(helm template check "${chart}" --namespace cloud-in-k8s \
    --set gateway.externalURL=https://cloud.example.test --set sqlBackend.enabled=true --set-json "${override}" 2>&1)"; then
    echo "chart validation: accepted ${override} with the SQL backend" >&2
    return 1
  fi
  if [[ "${output}" != *"${expected}"* ]]; then
    echo "chart validation: ${override} was refused without saying \"${expected}\":" >&2
    echo "${output}" >&2
    return 1
  fi
}
pinned="ghcr.io/cloudnative-pg/postgresql:17@sha256:$(printf 'a%.0s' {1..64})"
expect_sql_refusal 'the image of "POSTGRES_17" must be pinned by digest' \
  'sql.versions=[{"name":"POSTGRES_17","image":"ghcr.io/cloudnative-pg/postgresql:17"}]'
expect_sql_refusal 'the image of "POSTGRES_17" must be pinned by digest' 'sql.versions=[{"name":"POSTGRES_17"}]'
expect_sql_refusal 'is older than POSTGRES_16, the oldest version the platform supports' \
  "sql.versions=[{\"name\":\"POSTGRES_15\",\"image\":\"${pinned}\"}]"
expect_sql_refusal 'version "POSTGRES_17" is listed twice' \
  "sql.versions=[{\"name\":\"POSTGRES_17\",\"image\":\"${pinned}\"},{\"name\":\"POSTGRES_17\",\"image\":\"${pinned}\"}]"
expect_sql_refusal 'tier "db-f1-micro" is listed twice' \
  'sql.tiers=[{"name":"db-f1-micro","milliCpu":1000,"ramBytes":1,"diskQuotaGb":10},{"name":"db-f1-micro","milliCpu":1000,"ramBytes":1,"diskQuotaGb":10}]'
expect_sql_refusal 'flag "timezone" is listed twice' 'sql.flags=[{"name":"timezone","type":"string"},{"name":"timezone","type":"string"}]'
expect_sql_refusal 'sql.cnpgNamespace "Not A Namespace" is not a namespace name' 'sql.cnpgNamespace="Not A Namespace"'
expect_sql_refusal 'sql.backupStore: the bucket is missing' 'sql.backupStore={"credentialsSecret":"sql-backup-credentials"}'
expect_sql_refusal 'sql.backupStore: the bucket is missing' 'sql.backupStore={"endpoint":"https://s3.example.test"}'
expect_sql_refusal 'sql.backupStore: credentialsSecret is missing' 'sql.backupStore={"bucket":"sql-backups"}'
expect_sql_refusal 'sql.backupStore.egressCIDRs: "192.0.2.7" is not a CIDR range' \
  'sql.backupStore={"bucket":"sql-backups","credentialsSecret":"sql-backup-credentials","egressCIDRs":["192.0.2.7"]}'
# With the backend off, what the SQL values hold is not looked at.
helm template check "${chart}" --namespace cloud-in-k8s --set gateway.externalURL=https://cloud.example.test \
  --set-json 'sql.versions=[{"name":"POSTGRES_17"}]' >/dev/null
echo "chart validation: with the SQL backend, the chart refuses an image without a digest, duplicates and a backup store that is not whole"

# Instances need both backends. With one only, the workloads hold no access right on KubeVirt's
# kinds, on pods or their logs, nor on Secrets outside the platform namespace.
platform_secret_rules="$(helm template check "${chart}" --namespace cloud-in-k8s \
  --set gateway.externalURL=https://cloud.example.test --show-only templates/rbac.yaml | grep --count '"secrets"')"
for values in network-values.yaml compute-values.yaml; do
  rights="$(helm template check "${chart}" --namespace cloud-in-k8s \
    --values "${chart}/ci/${values}" --show-only templates/rbac.yaml)"
  if grep --quiet --extended-regexp '"kubevirt\.io"|"pods"|"pods/log"|rolebindings|ValidatingAdmissionPolicy' <<<"${rights}"; then
    echo "chart validation: with ${values}, one backend only, the chart grants access rights on virtual machines or pods" >&2
    exit 1
  fi
  if [[ "$(grep --count '"secrets"' <<<"${rights}")" != "${platform_secret_rules}" ]]; then
    echo "chart validation: with ${values}, one backend only, the chart grants access rights on Secrets beyond the platform's own" >&2
    exit 1
  fi
  # The only right on instances with one backend is reading them, which the network backend needs.
  instance_rules="$(grep --count computeinstances <<<"${rights}" || true)"
  read_rules="$(grep --after-context=1 --line-regexp --fixed-strings '    resources: ["computeinstances"]' <<<"${rights}" |
    grep --count --line-regexp --fixed-strings '    verbs: ["get", "list", "watch"]' || true)"
  if [[ "${instance_rules}" != "${read_rules}" ]]; then
    echo "chart validation: with ${values}, one backend only, the chart grants more than reading instances" >&2
    exit 1
  fi
done
echo "chart validation: with one backend only, the workloads hold no access right on virtual machines, pods or project Secrets"

# With both, the controller drives virtual machines, resets them through their instance, follows
# and patches the pods that run them, and manages the Secret of each instance without listing
# any; the gateway finds those pods and reads their log.
rights="$(helm template check "${chart}" --namespace cloud-in-k8s \
  --values "${chart}/ci/instances-values.yaml" --show-only templates/rbac.yaml)"
expect_rule "the controller drives virtual machines" '["virtualmachines"]' '["get", "list", "watch", "create", "patch", "delete"]'
expect_rule "the controller resets virtual machines" '["virtualmachineinstances"]' '["get", "list", "watch", "delete"]'
expect_rule "the controller follows the pods of instances" '["pods"]' '["list", "watch"]'
expect_rule "the controller patches the pods of instances, in project namespaces" '["pods"]' '["patch"]'
expect_rule "the controller binds its rights in project namespaces" '["rolebindings"]' '["get", "list", "watch", "create"]'
expect_rule "the controller manages the Secret of an instance" '["secrets"]' '["get", "create", "patch", "delete"]'
expect_rule "the controller deletes the disks of an instance" '["computedisks"]' '["delete"]'
expect_rule "the controller reconciles instances" '["computeinstances"]' '["get", "list", "watch", "update"]'
expect_rule "the gateway stores instances" '["computeinstances"]' '["get", "list", "create", "update", "delete"]'
expect_rule "the gateway reads the serial port of instances, in project namespaces" '["pods/log"]' '["get"]'
if [[ "$(grep --count '"kubevirt\.io"' <<<"${rights}")" != 2 || "$(grep --count '"pods"' <<<"${rights}")" != 2 ||
  "$(grep --count '"pods/log"' <<<"${rights}")" != 1 || "$(grep --count '"secrets"' <<<"${rights}")" != "$((platform_secret_rules + 1))" ]]; then
  echo "chart validation: with both backends, the chart grants more on virtual machines, pods or Secrets than the rules checked" >&2
  exit 1
fi
secret_rules="$(grep --after-context=1 '"secrets"' <<<"${rights}")"
if grep --quiet --extended-regexp '"list"|"watch"' <<<"${secret_rules}"; then
  echo "chart validation: with both backends, a workload may list or watch Secrets" >&2
  exit 1
fi
# The rights on Secrets and the right to patch pods are in a role the chart binds nowhere: the
# controller binds it to itself in project namespaces, and an admission policy holds it to that.
bound="$(helm template check "${chart}" --namespace cloud-in-k8s --values "${chart}/ci/instances-values.yaml" \
  --show-only templates/rbac.yaml | grep --after-context=12 --extended-regexp '^kind: (Cluster)?RoleBinding$')"
if grep --quiet --extended-regexp 'instance-(workloads|console)' <<<"${bound}"; then
  echo "chart validation: the chart binds the roles of project namespaces itself" >&2
  exit 1
fi
workload_role="$(sed -n '/^kind: ClusterRole$/,/^---$/p' <<<"${rights}" | sed -n '/name: check-instance-workloads/,/^---$/p')"
controller_role="$(sed -n '/^kind: ClusterRole$/,/^---$/p' <<<"${rights}" | sed -n '/name: check-controller$/,/^---$/p')"
if ! grep --quiet '"secrets"' <<<"${workload_role}" || grep --quiet '"secrets"' <<<"${controller_role}"; then
  echo "chart validation: the controller holds rights on Secrets in every namespace, rather than in project namespaces only" >&2
  exit 1
fi
console_role="$(sed -n '/^kind: ClusterRole$/,/^---$/p' <<<"${rights}" | sed -n '/name: check-instance-console/,/^---$/p')"
gateway_role="$(sed -n '/^kind: ClusterRole$/,/^---$/p' <<<"${rights}" | sed -n '/name: check-gateway$/,/^---$/p')"
if ! grep --quiet '"pods/log"' <<<"${console_role}" || grep --quiet '"pods' <<<"${gateway_role}"; then
  echo "chart validation: the gateway holds rights on pods in every namespace, rather than on their logs in project namespaces only" >&2
  exit 1
fi
for expected in 'kind: ValidatingAdmissionPolicy' 'kind: ValidatingAdmissionPolicyBinding' \
  'request.userInfo.username == "system:serviceaccount:cloud-in-k8s:check-controller"' \
  '"cloudk8s.dev/project-id" in namespaceObject.metadata.labels' 'validationActions: ["Deny"]'; do
  if ! grep --quiet --fixed-strings -- "${expected}" <<<"${rights}"; then
    echo "chart validation: with both backends, the admission policy on the controller's role bindings lacks: ${expected}" >&2
    exit 1
  fi
done
echo "chart validation: with both backends, the workloads hold exactly the expected rights on virtual machines, pods and Secrets"

# Workforce pools and providers are served and read by the gateway and kept as declared by the
# bootstrap, in every installation; the controller holds no right on them.
rights="$(helm template check "${chart}" --namespace cloud-in-k8s \
  --set gateway.externalURL=https://cloud.example.test --show-only templates/rbac.yaml)"
for component in gateway bootstrap controller; do
  role="$(sed -n '/^kind: ClusterRole$/,/^---$/p' <<<"${rights}" | sed -n "/name: check-${component}\$/,/^---\$/p")"
  granted="$(grep --after-context=1 --fixed-strings 'resources: ["iamworkforcepools", "iamworkforcepoolproviders"]' <<<"${role}" || true)"
  if [[ "${component}" == controller ]]; then
    if grep --quiet 'iamworkforcepool' <<<"${role}"; then
      echo "chart validation: the controller holds rights on workforce pools" >&2
      exit 1
    fi
  elif ! grep --quiet --fixed-strings 'verbs: ["get", "list", "create", "update", "delete"]' <<<"${granted}"; then
    echo "chart validation: the ${component} lacks get, list, create, update and delete on workforce pools and providers" >&2
    exit 1
  fi
done
echo "chart validation: the gateway and the bootstrap hold the expected rights on workforce pools and providers"

# The bootstrap rewrites the federated administrators of the platform policy: it reads and
# updates that policy, by name, and no other.
bootstrap_role="$(sed -n '/^kind: Role$/,/^---$/p' <<<"${rights}" | sed -n '/name: check-bootstrap$/,/^---$/p')"
policy_rules="$(grep --after-context=2 --fixed-strings 'resources: ["iampolicies"]' <<<"${bootstrap_role}")"
if ! grep --quiet --fixed-strings 'resourceNames: ["platform"]' <<<"${policy_rules}" ||
  ! grep --quiet --fixed-strings 'verbs: ["get", "update"]' <<<"${policy_rules}"; then
  echo "chart validation: the bootstrap may not read and update the platform policy" >&2
  exit 1
fi
if [[ "$(grep --count '"update"' <<<"${policy_rules}")" != 1 ]] ||
  grep --quiet --fixed-strings 'iampolicies' <<<"$(sed -n '/^kind: ClusterRole$/,/^---$/p' <<<"${rights}" | sed -n '/name: check-bootstrap$/,/^---$/p')"; then
  echo "chart validation: the bootstrap may update policies other than the platform's" >&2
  exit 1
fi
echo "chart validation: the bootstrap updates the platform policy, and no other"

# The declared pools and administrators reach the bootstrap: it reads the configuration file.
job="$(helm template check "${chart}" --namespace cloud-in-k8s \
  --values "${chart}/ci/federation-values.yaml" --show-only templates/bootstrap-job.yaml)"
if ! grep --quiet -- '--config=/etc/cloud-in-k8s/config.json' <<<"${job}" || ! grep --quiet 'name: check-config' <<<"${job}"; then
  echo "chart validation: the bootstrap does not read the configuration file" >&2
  exit 1
fi
echo "chart validation: the bootstrap reads the declared pools and administrators"

# The organization's display name reaches the configuration file, and an unknown key under
# organization is still refused (checked above with organization.Id).
named="$(helm template check "${chart}" --namespace cloud-in-k8s --set gateway.externalURL=https://cloud.example.test \
  --set organization.displayName="Example Corp" --show-only templates/config.yaml)"
if [[ "${named}" != *'\"organization\":{\"displayName\":\"Example Corp\",\"id\":\"0\"}'* ]]; then
  echo "chart validation: the organization's display name does not reach the configuration file:" >&2
  echo "${named}" >&2
  exit 1
fi
echo "chart validation: the organization's display name reaches the configuration file"

# The gateway keeps the cluster-scoped folders, the folder policies of the platform namespace,
# and the lease that serializes changes to the hierarchy, in that namespace only.
gateway_cluster_role="$(sed -n '/^kind: ClusterRole$/,/^---$/p' <<<"${rights}" | sed -n '/name: check-gateway$/,/^---$/p')"
gateway_role="$(sed -n '/^kind: Role$/,/^---$/p' <<<"${rights}" | sed -n '/name: check-gateway$/,/^---$/p')"
expect_grant() {
  local what="$1" role="$2" resources="$3" verbs="$4" granted
  granted="$(grep --after-context=1 --fixed-strings "resources: ${resources}" <<<"${role}" || true)"
  if ! grep --quiet --fixed-strings "verbs: ${verbs}" <<<"${granted}"; then
    echo "chart validation: ${what}: expected ${resources} with ${verbs}" >&2
    exit 1
  fi
}
expect_grant "the gateway keeps folders" "${gateway_cluster_role}" '["folders"]' '["get", "list", "create", "update", "delete"]'
expect_grant "the gateway keeps folder policies" "${gateway_role}" '["iampolicies"]' '["list", "create", "delete"]'
expect_grant "the gateway creates the hierarchy lease" "${gateway_role}" '["leases"]' '["create"]'
hierarchy_lease="$(grep --after-context=1 --fixed-strings 'resourceNames: ["hierarchy"]' <<<"${gateway_role}" || true)"
if ! grep --quiet --fixed-strings 'verbs: ["get", "update", "delete"]' <<<"${hierarchy_lease}"; then
  echo "chart validation: the gateway must hold the hierarchy lease, and only it, by name" >&2
  exit 1
fi
if grep --quiet '"leases"' <<<"${gateway_cluster_role}"; then
  echo "chart validation: the gateway holds leases outside the platform namespace" >&2
  exit 1
fi
echo "chart validation: the gateway keeps folders, their policies and the hierarchy lease"
