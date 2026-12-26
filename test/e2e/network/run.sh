#!/usr/bin/env bash
#
# Dataplane check of the network backend: networks, subnetworks, firewall rules, Cloud NAT and
# private services access are created with gcloud and the Service Networking API, then probe
# pods attached to the subnetworks and to a producer block prove what traffic passes and what
# does not. It needs a cluster running Kube-OVN and Multus, a gateway installed
# with the network backend enabled, and kubectl pointing at that cluster.
#
# Usage: run.sh <gateway-url> <admin-key-file>
#
# Environment:
#   E2E_REGION           Region of the installation to use (default: us-central1).
#   E2E_PROBE_IMAGE      Image of the probe pods; it must provide /agnhost.
#   E2E_OUTSIDE_ADDRESS  Address, outside the cluster, of an "agnhost netexec" server listening
#                        on port 8080. When set, Cloud NAT is checked against it; otherwise the
#                        NAT checks are skipped, and the run says so.
#   E2E_OUTSIDE_CONNECT  Command that opens a TCP connection from outside the cluster to the
#                        host:port given as its last argument, for the check that NAT opens no
#                        inbound access. Skipped when unset.

set -euo pipefail

readonly REGION="${E2E_REGION:-us-central1}"
readonly PROBE_IMAGE="${E2E_PROBE_IMAGE:-registry.k8s.io/e2e-test-images/agnhost:2.53}"
readonly OUTSIDE_ADDRESS="${E2E_OUTSIDE_ADDRESS:-}"
readonly OUTSIDE_CONNECT="${E2E_OUTSIDE_CONNECT:-}"
readonly PORT=8080
readonly SETTLE_ATTEMPTS=20

err() {
  echo "network e2e: $*" >&2
}

step() {
  echo
  echo "==> $*"
}

fail() {
  err "FAILED: $*"
  exit 1
}

#######################################
# Prints a field of the status of a Compute custom resource of the project.
# Globals:
#   NAMESPACE
# Arguments:
#   Kind, object name, JSON path inside the status.
#######################################
status_of() {
  kubectl --namespace "${NAMESPACE}" get "$1" "$2" --output "jsonpath={.status.$3}"
}

#######################################
# Prints the security group of a network tag, as its network publishes it.
# Globals:
#   NAMESPACE
# Arguments:
#   Network, tag.
#######################################
tag_group() {
  kubectl --namespace "${NAMESPACE}" get computenetwork "$1" --output json |
    jq --raw-output --arg tag "$2" '.status.tagSecurityGroups[$tag] // empty'
}

#######################################
# Starts a probe pod attached to a subnetwork: an HTTP server that also serves as a client.
# The pod reaches the ranges given as routes through the gateway of its subnetwork; everything
# else stays on the cluster network.
# Globals:
#   NAMESPACE, REGION, PROBE_IMAGE, PORT
# Arguments:
#   Pod name, network, subnetwork, comma-separated network tags (may be empty), then the
#   destinations to route through the subnetwork.
#######################################
probe() {
  local name="$1" network="$2" subnetwork="$3" tags="$4"
  shift 4
  local attachment gateway provider groups tag group routes="" destination
  attachment="$(status_of computesubnetwork "${REGION}.${subnetwork}" attachment)"
  [[ -n "${attachment}" ]] || fail "subnetwork ${subnetwork} publishes no attachment"
  gateway="$(gcloud compute networks subnets describe "${subnetwork}" --project="${PROJECT}" \
    --region="${REGION}" --format='value(gatewayAddress)')"
  provider="${attachment}.${NAMESPACE}.ovn"
  groups="$(status_of computenetwork "${network}" securityGroup)"
  [[ -n "${groups}" ]] || fail "network ${network} publishes no security group"
  for tag in ${tags//,/ }; do
    group="$(tag_group "${network}" "${tag}")"
    [[ -n "${group}" ]] || fail "network ${network} publishes no security group for tag ${tag}"
    groups+=",${group}"
  done
  for destination in "$@"; do
    routes+="${routes:+,}{\"dst\":\"${destination}\",\"gw\":\"${gateway}\"}"
  done

  kubectl apply --filename - <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: ${name}
  namespace: ${NAMESPACE}
  annotations:
    k8s.v1.cni.cncf.io/networks: ${NAMESPACE}/${attachment}
    ${provider}.kubernetes.io/port_security: "true"
    ${provider}.kubernetes.io/security_groups: ${groups}
    ${provider}.kubernetes.io/routes: '[${routes}]'
spec:
  automountServiceAccountToken: false
  terminationGracePeriodSeconds: 1
  securityContext:
    runAsNonRoot: true
    runAsUser: 65532
    seccompProfile:
      type: RuntimeDefault
  containers:
    - name: probe
      image: ${PROBE_IMAGE}
      args: ["netexec", "--http-port=${PORT}"]
      securityContext:
        allowPrivilegeEscalation: false
        capabilities:
          drop: ["ALL"]
EOF
}

#######################################
# Prints the address a probe pod holds on a subnetwork.
# Globals:
#   NAMESPACE, REGION
# Arguments:
#   Pod name, subnetwork.
#######################################
address_of() {
  local attachment
  attachment="$(status_of computesubnetwork "${REGION}.$2" attachment)"
  kubectl --namespace "${NAMESPACE}" get pod "$1" --output json |
    jq --raw-output --arg key "${attachment}.${NAMESPACE}.ovn.kubernetes.io/ip_address" '.metadata.annotations[$key] // empty'
}

#######################################
# Tries once to open a TCP connection from a probe pod.
# Globals:
#   NAMESPACE
# Arguments:
#   Pod name, host:port.
#######################################
connects() {
  kubectl --namespace "${NAMESPACE}" exec "$1" -- /agnhost connect --timeout=3s "$2" >/dev/null 2>&1
}

#######################################
# Fails unless connections from a probe pod come to succeed.
# Arguments:
#   What is being checked, pod name, host:port.
#######################################
expect_open() {
  local what="$1" attempt
  for ((attempt = 0; attempt < SETTLE_ATTEMPTS; attempt++)); do
    if connects "$2" "$3"; then
      echo "open:    ${what}"
      return
    fi
    sleep 2
  done
  fail "${what}: the connection from $2 to $3 does not succeed"
}

#######################################
# Fails unless connections from a probe pod come to be refused, and stay so.
# Arguments:
#   What is being checked, pod name, host:port.
#######################################
expect_closed() {
  local what="$1" attempt refused=0
  for ((attempt = 0; attempt < SETTLE_ATTEMPTS; attempt++)); do
    if connects "$2" "$3"; then
      refused=0
      sleep 2
    else
      refused=$((refused + 1))
      if ((refused == 3)); then
        echo "closed:  ${what}"
        return
      fi
    fi
  done
  fail "${what}: the connection from $2 to $3 succeeds"
}

#######################################
# Cloud NAT against a server outside the cluster.
# Globals:
#   NAMESPACE, OUTSIDE_ADDRESS, OUTSIDE_CONNECT, PORT, PROJECT, REGION
#######################################
check_nat() {
  local outside="${OUTSIDE_ADDRESS}:${PORT}" nat_address seen

  step "Cloud NAT: no outbound access without it"
  expect_closed "a network without NAT reaches no outside address" client-a "${outside}"

  step "Cloud NAT: all subnetworks"
  gcloud compute routers create e2e-router --project="${PROJECT}" --region="${REGION}" --network=e2e-net-a
  gcloud compute routers nats create e2e-nat --project="${PROJECT}" --region="${REGION}" --router=e2e-router \
    --auto-allocate-nat-external-ips --nat-all-subnet-ip-ranges
  nat_address="$(gcloud compute routers get-status e2e-router --project="${PROJECT}" --region="${REGION}" \
    --format='value(result.natStatus[0].autoAllocatedNatIps[0])')"
  [[ -n "${nat_address}" ]] || fail "the router status reports no NAT address"
  expect_open "a covered subnetwork reaches an outside address" client-a "${outside}"
  expect_open "the other covered subnetwork reaches it too" client-b "${outside}"
  # The outside server answers /clientip with the address and port it sees the caller at.
  seen="$(kubectl --namespace "${NAMESPACE}" exec client-a -- curl --silent --max-time 5 "http://${outside}/clientip")"
  [[ "${seen%%:*}" == "${nat_address}" ]] ||
    fail "connections leave from ${seen%%:*}, the router reports ${nat_address}"
  echo "source:  connections leave from the address the router reports, ${nat_address}"
  local gateway
  gateway="$(status_of computenetwork e2e-net-a gateway)"
  if [[ -z "${gateway}" ]] || ! kubectl get vpc-nat-gateways.kubeovn.io "${gateway}" >/dev/null; then
    fail "the network does not name the gateway its NAT goes through"
  fi
  if [[ -n "${OUTSIDE_CONNECT}" ]]; then
    local outside_connect
    read -r -a outside_connect <<<"${OUTSIDE_CONNECT}"
    if "${outside_connect[@]}" "${nat_address}:${PORT}" >/dev/null 2>&1; then
      fail "a connection from outside to the NAT address reached a workload"
    fi
    echo "closed:  a connection from outside to the NAT address"
  else
    echo "E2E_OUTSIDE_CONNECT is not set, NOT CHECKED: NAT opens no inbound access"
  fi

  step "Cloud NAT: a subnetwork created afterwards is covered"
  gcloud compute networks subnets create e2e-sub-late --project="${PROJECT}" --region="${REGION}" \
    --network=e2e-net-a --range=10.10.2.0/24
  probe client-late e2e-net-a e2e-sub-late "" 10.0.0.0/8 "${OUTSIDE_ADDRESS}/32"
  kubectl --namespace "${NAMESPACE}" wait --for=condition=Ready pod/client-late --timeout=300s
  expect_open "a subnetwork created after the NAT reaches an outside address" client-late "${outside}"

  step "Cloud NAT: listed subnetworks only"
  gcloud compute routers nats update e2e-nat --project="${PROJECT}" --region="${REGION}" --router=e2e-router \
    --nat-custom-subnet-ip-ranges=e2e-sub-a
  expect_open "the listed subnetwork still reaches an outside address" client-a "${outside}"
  expect_closed "a subnetwork that is not listed no longer does" client-b "${outside}"

  step "Cloud NAT: removed"
  gcloud compute routers nats delete e2e-nat --project="${PROJECT}" --region="${REGION}" --router=e2e-router
  expect_closed "without its NAT the network reaches no outside address" client-a "${outside}"
  local attempt
  for ((attempt = 0; attempt < SETTLE_ATTEMPTS; attempt++)); do
    [[ -n "$(status_of computenetwork e2e-net-a gateway)" ]] || break
    sleep 2
  done
  [[ -z "$(status_of computenetwork e2e-net-a gateway)" ]] ||
    fail "a network with neither NAT nor external address kept its gateway"
  echo "removed: the gateway of a network with neither NAT nor external address"
  gcloud compute routers delete e2e-router --project="${PROJECT}" --region="${REGION}"
}

#######################################
# Starts a probe pod on a producer subnetwork, as a producer service would: it routes the
# consumer's ranges through the gateway of its block.
# Globals:
#   NAMESPACE, PROBE_IMAGE, PORT
# Arguments:
#   Pod name, producer subnetwork, then the destinations to route through it.
#######################################
producer_probe() {
  local name="$1" block="$2"
  shift 2
  local attachment gateway routes="" destination
  attachment="$(status_of producersubnetwork "${block}" attachment)"
  gateway="$(status_of producersubnetwork "${block}" gateway)"
  [[ -n "${attachment}" && -n "${gateway}" ]] || fail "producer subnetwork ${block} publishes no attachment"
  for destination in "$@"; do
    routes+="${routes:+,}{\"dst\":\"${destination}\",\"gw\":\"${gateway}\"}"
  done

  kubectl apply --filename - <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: ${name}
  namespace: ${NAMESPACE}
  annotations:
    k8s.v1.cni.cncf.io/networks: ${NAMESPACE}/${attachment}
    ${attachment}.${NAMESPACE}.ovn.kubernetes.io/routes: '[${routes}]'
spec:
  automountServiceAccountToken: false
  terminationGracePeriodSeconds: 1
  securityContext:
    runAsNonRoot: true
    runAsUser: 65532
    seccompProfile:
      type: RuntimeDefault
  containers:
    - name: probe
      image: ${PROBE_IMAGE}
      args: ["netexec", "--http-port=${PORT}"]
      securityContext:
        allowPrivilegeEscalation: false
        capabilities:
          drop: ["ALL"]
EOF
}

#######################################
# Calls the Service Networking API of the gateway, then waits for the operation it answers with.
# gcloud's services vpc-peerings commands cannot be pointed at the gateway, so this is REST.
# Globals:
#   GATEWAY_URL
# Arguments:
#   HTTP method, path under /servicenetworking/v1/, JSON body.
#######################################
service_networking() {
  local token answer attempt
  token="$(gcloud auth print-access-token)"
  answer="$(curl --silent --show-error --fail-with-body -X "$1" -H "Authorization: Bearer ${token}" \
    -H 'Content-Type: application/json' --data "$3" "${GATEWAY_URL}/servicenetworking/v1/$2")"
  for ((attempt = 0; attempt < 60; attempt++)); do
    if [[ "$(jq --raw-output '.done // false' <<<"${answer}")" == "true" ]]; then
      ! jq --exit-status '.error' <<<"${answer}" >/dev/null || fail "operation failed: ${answer}"
      return
    fi
    sleep 2
    answer="$(curl --silent --show-error --fail-with-body -H "Authorization: Bearer ${token}" \
      "${GATEWAY_URL}/servicenetworking/v1/$(jq --raw-output '.name' <<<"${answer}")")"
  done
  fail "operation $(jq --raw-output '.name' <<<"${answer}") did not finish"
}

#######################################
# Private services access: a producer block reached through the connection of a network whose
# NAT covers one of its subnetworks, from both subnetworks and with their own addresses, and not
# from another network with the same range.
# Globals:
#   NAMESPACE, PORT, PROJECT, REGION
#######################################
check_private_services_access() {
  local network producer seen address client vpc attempt
  step "private services access: a range, a connection, a NAT covering one subnetwork"
  gcloud compute routers create e2e-psa-router --project="${PROJECT}" --region="${REGION}" --network=e2e-net-a
  gcloud compute routers nats create e2e-psa-nat --project="${PROJECT}" --region="${REGION}" \
    --router=e2e-psa-router --auto-allocate-nat-external-ips --nat-custom-subnet-ip-ranges=e2e-sub-a
  gcloud compute addresses create e2e-psa --project="${PROJECT}" --global --purpose=VPC_PEERING \
    --addresses=10.60.0.0 --prefix-length=16 --network=e2e-net-a
  network="projects/$(gcloud projects describe "${PROJECT}" --format='value(projectNumber)')/global/networks/e2e-net-a"
  service_networking POST services/servicenetworking.googleapis.com/connections \
    "$(jq --null-input --compact-output --arg network "${network}" '{network: $network, reservedPeeringRanges: ["e2e-psa"]}')"
  vpc="cloud-$(kubectl --namespace "${NAMESPACE}" get servicenetworkingconnection e2e-net-a \
    --output jsonpath='{.metadata.uid}' | tr -d - | cut -c1-12)"

  step "private services access: a producer block and a workload on it"
  kubectl apply --filename - <<EOF
apiVersion: cloudk8s.dev/v1alpha1
kind: ProducerSubnetwork
metadata:
  name: e2e-psa-block
  namespace: ${NAMESPACE}
spec:
  connection: e2e-net-a
  region: ${REGION}
  prefixLength: 24
EOF
  kubectl --namespace "${NAMESPACE}" wait --for=condition=Ready producersubnetwork/e2e-psa-block --timeout=300s
  producer_probe producer e2e-psa-block 10.10.0.0/16
  probe client-x e2e-net-b e2e-sub-x "" 10.0.0.0/8
  kubectl --namespace "${NAMESPACE}" wait --for=condition=Ready pod/producer pod/client-x --timeout=300s
  producer="$(kubectl --namespace "${NAMESPACE}" get pod producer --output json |
    jq --raw-output --arg key "$(status_of producersubnetwork e2e-psa-block attachment).${NAMESPACE}.ovn.kubernetes.io/ip_address" \
      '.metadata.annotations[$key] // empty')"
  [[ -n "${producer}" ]] || fail "the producer probe holds no address on its block"

  step "private services access: reached from both subnetworks, with their own addresses"
  for client in client-a client-b; do
    expect_open "${client} reaches the producer through the connection" "${client}" "${producer}:${PORT}"
    address="$(address_of "${client}" "$([[ "${client}" == client-a ]] && echo e2e-sub-a || echo e2e-sub-b)")"
    seen="$(kubectl --namespace "${NAMESPACE}" exec "${client}" -- curl --silent --max-time 5 "http://${producer}:${PORT}/clientip")"
    [[ "${seen%%:*}" == "${address}" ]] || fail "the producer sees ${client} as ${seen%%:*}, not ${address}"
    echo "source:  the producer sees ${client} at its own address, ${address}"
  done
  expect_closed "another network with the same subnetwork range does not reach the producer" client-x "${producer}:${PORT}"

  step "private services access: the producer reaches the network, as its firewall rules allow"
  address="$(address_of client-a e2e-sub-a):${PORT}"
  expect_closed "without a rule for the producer block, the network refuses it" producer "${address}"
  gcloud compute firewall-rules create e2e-allow-producer --project="${PROJECT}" --network=e2e-net-a \
    --allow="tcp:${PORT}" --source-ranges=10.60.0.0/16
  expect_open "a rule for the producer block admits it" producer "${address}"
  gcloud compute firewall-rules delete e2e-allow-producer --project="${PROJECT}"

  step "private services access: removed"
  kubectl --namespace "${NAMESPACE}" delete pod producer client-x --wait --timeout=120s
  kubectl --namespace "${NAMESPACE}" delete producersubnetwork e2e-psa-block --wait --timeout=120s
  service_networking POST services/servicenetworking.googleapis.com/connections/servicenetworking-googleapis-com \
    "$(jq --null-input --compact-output --arg network "${network}" '{consumerNetwork: $network}')"
  for ((attempt = 0; attempt < SETTLE_ATTEMPTS; attempt++)); do
    kubectl get vpcs.kubeovn.io "${vpc}" >/dev/null 2>&1 || break
    sleep 2
  done
  ! kubectl get vpcs.kubeovn.io "${vpc}" >/dev/null 2>&1 || fail "the producer VPC ${vpc} outlived its connection"
  echo "removed: the producer VPC"
  gcloud compute addresses delete e2e-psa --project="${PROJECT}" --global
  gcloud compute routers nats delete e2e-psa-nat --project="${PROJECT}" --region="${REGION}" --router=e2e-psa-router
  gcloud compute routers delete e2e-psa-router --project="${PROJECT}" --region="${REGION}"
}

main() {
  if (($# != 2)); then
    err "usage: run.sh <gateway-url> <admin-key-file>"
    exit 2
  fi
  local gateway_url="${1%/}"
  GATEWAY_URL="${gateway_url}"
  readonly GATEWAY_URL
  local admin_key
  admin_key="$(cd "$(dirname "$2")" && pwd)/$(basename "$2")"

  WORK_DIR="$(mktemp -d)"
  readonly WORK_DIR
  trap 'rm -rf "${WORK_DIR}"' EXIT

  # An isolated gcloud configuration: the caller's own accounts and settings are never touched.
  export CLOUDSDK_CONFIG="${WORK_DIR}/gcloud"
  export CLOUDSDK_CORE_DISABLE_PROMPTS=1
  export CLOUDSDK_CORE_DISABLE_USAGE_REPORTING=true
  export CLOUDSDK_COMPONENT_MANAGER_DISABLE_UPDATE_CHECK=true
  export CLOUDSDK_API_ENDPOINT_OVERRIDES_CLOUDRESOURCEMANAGER="${gateway_url}/cloudresourcemanager/"
  export CLOUDSDK_API_ENDPOINT_OVERRIDES_COMPUTE="${gateway_url}/compute/v1/"

  PROJECT="net-e2e-$(date +%s)"
  NAMESPACE="cloud-${PROJECT}"
  readonly PROJECT NAMESPACE

  step "gcloud: project ${PROJECT}, three networks, two of them with the same range"
  gcloud auth activate-service-account --key-file="${admin_key}" --quiet
  gcloud projects create "${PROJECT}" --no-enable-cloud-apis
  local network
  for network in e2e-net-a e2e-net-b e2e-net-c; do
    gcloud compute networks create "${network}" --project="${PROJECT}" --subnet-mode=custom
  done
  gcloud compute networks subnets create e2e-sub-a --project="${PROJECT}" --region="${REGION}" \
    --network=e2e-net-a --range=10.10.0.0/24
  gcloud compute networks subnets create e2e-sub-b --project="${PROJECT}" --region="${REGION}" \
    --network=e2e-net-a --range=10.10.1.0/24
  # The same range in another network: networks do not share an address space.
  gcloud compute networks subnets create e2e-sub-x --project="${PROJECT}" --region="${REGION}" \
    --network=e2e-net-b --range=10.10.0.0/24
  gcloud compute networks subnets create e2e-sub-c --project="${PROJECT}" --region="${REGION}" \
    --network=e2e-net-c --range=10.20.0.0/24

  step "gcloud: the rules that name tags, so that their security groups exist, and an open third network"
  gcloud compute firewall-rules create e2e-web-from-batch --project="${PROJECT}" --network=e2e-net-a \
    --allow="tcp:${PORT}" --source-tags=batch --target-tags=web
  gcloud compute firewall-rules create e2e-open-c --project="${PROJECT}" --network=e2e-net-c \
    --allow="tcp:${PORT}" --source-ranges=10.0.0.0/8

  step "kubectl: probe pods"
  local routes=(10.0.0.0/8)
  if [[ -n "${OUTSIDE_ADDRESS}" ]]; then
    routes+=("${OUTSIDE_ADDRESS}/32")
  fi
  probe server-a e2e-net-a e2e-sub-a "" "${routes[@]}"
  probe client-a e2e-net-a e2e-sub-a "" "${routes[@]}"
  probe client-b e2e-net-a e2e-sub-b "" "${routes[@]}"
  probe web e2e-net-a e2e-sub-a web "${routes[@]}"
  probe batch e2e-net-a e2e-sub-a batch "${routes[@]}"
  probe server-c e2e-net-c e2e-sub-c "" "${routes[@]}"
  probe client-c e2e-net-c e2e-sub-c "" "${routes[@]}"
  kubectl --namespace "${NAMESPACE}" wait --for=condition=Ready pod --all --timeout=300s
  local server web_address client_address server_c
  server="$(address_of server-a e2e-sub-a):${PORT}"
  web_address="$(address_of web e2e-sub-a):${PORT}"
  client_address="$(address_of client-a e2e-sub-a)"
  server_c="$(address_of server-c e2e-sub-c):${PORT}"
  [[ "${server}" != ":${PORT}" && "${web_address}" != ":${PORT}" && -n "${client_address}" && "${server_c}" != ":${PORT}" ]] ||
    fail "a probe pod holds no address on its subnetwork"

  step "firewall: implied rules, target and source tags"
  expect_closed "a network without a matching rule refuses incoming connections" client-a "${server}"
  expect_open "a rule for a target tag, from a source tag" batch "${web_address}"
  expect_closed "the same rule does not admit a source without the tag" client-a "${web_address}"
  expect_closed "nor reach a target without the tag" batch "${server}"

  step "firewall: an allow rule, routing between subnetworks"
  gcloud compute firewall-rules create e2e-allow-internal --project="${PROJECT}" --network=e2e-net-a \
    --allow="tcp:${PORT}" --source-ranges=10.0.0.0/8
  expect_open "an allow rule admits a workload of the same subnetwork" client-a "${server}"
  expect_open "and one of another subnetwork of the network" client-b "${server}"

  step "isolation: both networks accept these sources, and still nothing crosses between them"
  expect_open "inside the third network, connections succeed" client-c "${server_c}"
  expect_closed "from the third network, nothing in the first is reached" client-c "${server}"
  expect_closed "from the first network, nothing in the third is reached" client-a "${server_c}"

  step "firewall: a deny rule of a lower priority number wins, until it is disabled"
  gcloud compute firewall-rules create e2e-deny-client --project="${PROJECT}" --network=e2e-net-a \
    --action=deny --rules="tcp:${PORT}" --priority=900 --source-ranges="${client_address}/32"
  expect_closed "the deny rule overrides the broader allow rule" client-a "${server}"
  expect_open "for its own range only" client-b "${server}"
  gcloud compute firewall-rules update e2e-deny-client --project="${PROJECT}" --disabled
  expect_open "a disabled rule has no effect" client-a "${server}"

  step "firewall: a deleted rule stops applying"
  gcloud compute firewall-rules delete e2e-allow-internal --project="${PROJECT}"
  expect_closed "without the allow rule connections are refused again" client-b "${server}"

  if [[ -n "${OUTSIDE_ADDRESS}" ]]; then
    check_nat
  else
    step "Cloud NAT"
    echo "E2E_OUTSIDE_ADDRESS is not set, NOT CHECKED: the Cloud NAT dataplane"
  fi

  check_private_services_access

  step "teardown: probe pods, then the project and everything made for it"
  kubectl --namespace "${NAMESPACE}" delete pod --all --wait --timeout=120s
  gcloud projects delete "${PROJECT}"
  local attempt remaining
  for ((attempt = 0; attempt < 60; attempt++)); do
    remaining="$(kubectl get vpcs.kubeovn.io,subnets.kubeovn.io,security-groups.kubeovn.io,vpc-nat-gateways.kubeovn.io,iptables-eips.kubeovn.io,iptables-snat-rules.kubeovn.io,iptables-fip-rules.kubeovn.io,vips.kubeovn.io,network-attachment-definitions.k8s.cni.cncf.io \
      --all-namespaces --selector "cloudk8s.dev/project-id=${PROJECT}" --output name)"
    if [[ -z "${remaining}" ]] && ! kubectl get namespace "${NAMESPACE}" >/dev/null 2>&1; then
      echo
      echo "network e2e: PASSED"
      return
    fi
    sleep 5
  done
  fail "deleting the project left objects behind: ${remaining:-namespace ${NAMESPACE}}"
}

# Run only when executed, so that the checks above can be sourced and exercised on their own.
if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
  main "$@"
fi
