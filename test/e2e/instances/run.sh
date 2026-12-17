#!/usr/bin/env bash
#
# Dataplane check of instances: an instance is created with gcloud from a small image, then its
# serial console and a probe pod on its subnetwork prove that the guest booted, was configured
# from its metadata, took the address the API reports, obeys the firewall rules of its network
# and of its tags, reaches outside addresses through Cloud NAT, gets and loses an external
# address, ephemeral then static, and gets and loses a disk while it runs. It needs a cluster
# running Kube-OVN, Multus, CDI and KubeVirt, a gateway installed with both backends enabled, and
# kubectl pointing at that cluster.
#
# The guest reports through its `user-data` metadata, passed to it as written: the image this
# suite boots, CirrOS, runs a script it is handed and knows nothing of cloud-init, so what the
# platform builds from `ssh-keys` and `startup-script` is not exercised here. CirrOS runs that
# script on its first boot only, so every check of what the guest reports comes before the power
# step, which stops, starts and resets it.
#
# Usage: run.sh <gateway-url> <admin-key-file>
#
# Environment:
#   E2E_REGION           Region of the installation to use (default: us-central1).
#   E2E_PROBE_IMAGE      Image of the probe pod; it must provide /agnhost.
#   E2E_IMAGE_PROJECT    Image project of the image to boot (default: cirros-cloud).
#   E2E_IMAGE_FAMILY     Image family to boot (default: cirros).
#   E2E_MACHINE_TYPE     Machine type of the instance (default: e2-micro).
#   E2E_DNS_SERVER       A DNS server of the installation's configuration, which the guest must
#                        have been handed (default: 1.1.1.1).
#   E2E_OUTSIDE_ADDRESS  Address, outside the cluster, of an "agnhost netexec" server listening
#                        on port 8080. When set, the guest must reach it through Cloud NAT, then
#                        from its external address; otherwise those checks are skipped, and the
#                        run says so.
#   E2E_OUTSIDE_CONNECT  Command that opens a TCP connection from outside the cluster to the
#                        host:port given as its last argument, for the checks that the external
#                        address of the guest admits what its firewall rules allow, and only
#                        that. Skipped when unset.
#   E2E_ISOLATION_CHECK  "false" skips the check that a guest reaches nothing of the cluster
#                        network through the pod that runs it (default: checked). That check
#                        reports what it finds and never fails the run.
#   E2E_GUEST_TIMEOUT    Seconds to wait for something to show in the guest (default: 900: a
#                        guest runs slowly where the cluster emulates its processor).

set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
readonly script_dir
# The probe pods and the connection checks are those of the network suite.
# shellcheck source=test/e2e/network/run.sh
source "${script_dir}/../network/run.sh"

readonly IMAGE_PROJECT="${E2E_IMAGE_PROJECT:-cirros-cloud}"
readonly IMAGE_FAMILY="${E2E_IMAGE_FAMILY:-cirros}"
readonly MACHINE_TYPE="${E2E_MACHINE_TYPE:-e2-micro}"
readonly DNS_SERVER="${E2E_DNS_SERVER:-1.1.1.1}"
readonly GUEST_TIMEOUT="${E2E_GUEST_TIMEOUT:-900}"
readonly ISOLATION_CHECK="${E2E_ISOLATION_CHECK:-true}"
readonly SSH_PORT=22
readonly DNS_PORT=53
# The address KubeVirt gives, inside the pod of a guest, to the bridge its first interface is on.
readonly POD_BRIDGE_ADDRESS=169.254.75.10
readonly INSTANCE=e2e-vm

#######################################
# Prints a field of the instance.
# Globals:
#   PROJECT, ZONE, INSTANCE
# Arguments:
#   gcloud format expression.
#######################################
instance_field() {
  gcloud compute instances describe "${INSTANCE}" --project="${PROJECT}" --zone="${ZONE}" --format="value($1)"
}

#######################################
# Prints what the guest wrote to its serial console since it booted.
# Globals:
#   PROJECT, ZONE, INSTANCE
#######################################
console() {
  gcloud compute instances get-serial-port-output "${INSTANCE}" --project="${PROJECT}" --zone="${ZONE}" 2>/dev/null
}

#######################################
# Prints the value the guest last reported for a key, empty when it reported none.
# Arguments:
#   Key.
#######################################
reported() {
  console | tr -d '\r' | sed -n "s/^e2e-report $1=//p" | tail -n 1
}

#######################################
# Waits until the guest reports a key with another value than the one given: a new connection
# leaves from a new port, so what it reports next was measured after the change just made.
# Globals:
#   GUEST_TIMEOUT
# Arguments:
#   Key, value last reported.
#######################################
await_new_report() {
  local waited
  for ((waited = 0; waited < GUEST_TIMEOUT; waited += 5)); do
    [[ "$(reported "$1")" != "$2" ]] && return
    sleep 5
  done
  fail "the guest kept reporting $1='$2'"
}

#######################################
# Waits until the last value the guest reported for a key matches a pattern, and fails, showing
# the end of the console, when it does not come to.
# Globals:
#   GUEST_TIMEOUT
# Arguments:
#   What is being checked, key, extended regular expression.
#######################################
expect_report() {
  local what="$1" key="$2" pattern="$3" waited value=""
  for ((waited = 0; waited < GUEST_TIMEOUT; waited += 5)); do
    value="$(reported "${key}")"
    if grep -qE "${pattern}" <<<"${value}"; then
      echo "guest:   ${what} (${key}=${value})"
      return
    fi
    sleep 5
  done
  console | tail -n 40 >&2 || true
  fail "${what}: the guest last reported ${key}='${value}', expected it to match '${pattern}'"
}

#######################################
# Prints the external address of the instance once it reads as expected: "held" waits for one,
# anything else for that exact value (empty for none). Addresses are taken and let go by the
# controller after the operation that asked for them.
# Globals:
#   GUEST_TIMEOUT
# Arguments:
#   Expected value, what it means.
#######################################
external_address() {
  local waited value
  for ((waited = 0; waited < GUEST_TIMEOUT; waited += 5)); do
    value="$(instance_field 'networkInterfaces[0].accessConfigs[0].natIP')"
    if [[ "${value}" == "$1" || ("$1" == "held" && -n "${value}") ]]; then
      echo "${value}"
      return
    fi
    sleep 5
  done
  fail "$2: the instance reports external address '${value}'"
}

#######################################
# Fails unless a connection from outside the cluster to host:port comes to succeed, or to be
# refused and to stay so.
# Globals:
#   OUTSIDE_CONNECT, SETTLE_ATTEMPTS
# Arguments:
#   "open" or "closed", what is being checked, host:port.
#######################################
expect_from_outside() {
  local outside_connect attempt opened=0 refused=0
  read -r -a outside_connect <<<"${OUTSIDE_CONNECT}"
  for ((attempt = 0; attempt < SETTLE_ATTEMPTS; attempt++)); do
    if "${outside_connect[@]}" "$3" >/dev/null 2>&1; then
      opened=$((opened + 1)) refused=0
    else
      refused=$((refused + 1)) opened=0
    fi
    if [[ ("$1" == "open" && "${opened}" -eq 1) || ("$1" == "closed" && "${refused}" -eq 3) ]]; then
      echo "$1: ${2}"
      return
    fi
    sleep 2
  done
  fail "$2: a connection from outside to $3 is not $1"
}

#######################################
# Prints the UID of the pod that runs the guest of the instance, empty when it has none.
# Globals:
#   NAMESPACE, INSTANCE, ZONE
#######################################
launcher_uid() {
  local owner
  owner="$(kubectl --namespace "${NAMESPACE}" get computeinstance "${ZONE}.${INSTANCE}" --output 'jsonpath={.metadata.uid}')"
  kubectl --namespace "${NAMESPACE}" get pods --selector "cloudk8s.dev/owner-uid=${owner},kubevirt.io=virt-launcher" \
    --field-selector=status.phase=Running --output 'jsonpath={.items[*].metadata.uid}'
}

#######################################
# Starts a pod that logs every UDP datagram it receives on the DNS port, and answers HTTP.
# Globals:
#   NAMESPACE, PROBE_IMAGE, PORT, DNS_PORT
# Arguments:
#   Pod name, then the annotations of the pod, as YAML lines indented by four spaces; none
#   leaves the pod on the cluster network alone.
#######################################
sink() {
  kubectl apply --filename - <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: $1
  namespace: ${NAMESPACE}
  annotations:
    e2e.cloudk8s.dev/role: sink
${2:-}
spec:
  automountServiceAccountToken: false
  terminationGracePeriodSeconds: 1
  containers:
    - name: sink
      image: ${PROBE_IMAGE}
      args: ["netexec", "--http-port=${PORT}", "--udp-port=${DNS_PORT}"]
      securityContext:
        runAsUser: 0
        allowPrivilegeEscalation: false
        capabilities:
          drop: ["ALL"]
          add: ["NET_BIND_SERVICE"]
EOF
}

#######################################
# Prints how many UDP datagrams a sink pod logged.
# Globals:
#   NAMESPACE
# Arguments:
#   Pod name.
#######################################
datagrams() {
  kubectl --namespace "${NAMESPACE}" logs "$1" | grep --count 'UDP' || true
}

#######################################
# Reports whether a guest reaches the cluster network through the pod that runs it. The pod
# keeps its interface on the cluster network, which the guest must not be able to use: a
# packet leaving that way would skip the firewall rules of its VPC network. The guest sends
# datagrams to a pod of its subnetwork, which proves it can send any, and the same to a pod of
# the cluster network, which must see none; it also tries a connection to that pod.
# Globals:
#   NAMESPACE
#######################################
report_isolation() {
  local waited
  for ((waited = 0; waited < 120; waited += 5)); do
    [[ "$(datagrams sink-vpc)" == 0 ]] || break
    sleep 5
  done
  if [[ "$(datagrams sink-vpc)" == 0 ]]; then
    echo "NOT CHECKED: the guest sent no datagram a pod of its own subnetwork received, so what it can send to the cluster network is unknown"
    return
  fi
  local bridge
  bridge="$(reported bridge)"
  if [[ -z "${bridge}" || "${bridge}" == "none" ]]; then
    echo "note:    the guest did not find the pod that runs it on its link: only packets it sends by its own routes are checked"
  else
    echo "note:    the guest hands its packets for the cluster network to the pod that runs it, at ${bridge}"
  fi
  if [[ "$(datagrams sink-cluster)" != 0 ]]; then
    echo "::warning::instances e2e: datagrams of a guest reached a pod of the cluster network through the pod that runs it"
    echo "FOUND:   a guest sends packets onto the cluster network, outside the firewall rules of its VPC network"
  else
    echo "closed:  datagrams of the guest do not reach a pod of the cluster network"
  fi
  local answer
  answer="$(reported cluster)"
  if [[ "${answer}" != "unreachable" ]]; then
    echo "::warning::instances e2e: a guest opened a connection to a pod of the cluster network (answer: ${answer})"
    echo "FOUND:   a guest reaches the cluster network, outside the firewall rules of its VPC network"
  else
    echo "closed:  the guest opens no connection to a pod of the cluster network"
  fi
}

#######################################
# Writes the script the guest runs at boot: every few seconds it reports on its console what
# the suite cannot see from outside.
# Globals:
#   OUTSIDE_ADDRESS, PORT, DNS_PORT, POD_BRIDGE_ADDRESS
# Arguments:
#   Path of the file to write, then the addresses of the sink pod of the subnetwork and of the
#   sink pod of the cluster network; empty when the isolation of the guest is not checked.
#######################################
write_guest_script() {
  local subnetwork_sink="${2:-}" cluster_sink="${3:-192.0.2.1}" send_datagrams=":" through_pod=":"
  if [[ -n "${subnetwork_sink}" ]]; then
    # A name lookup is a datagram every guest can send; nc sends one too where it can.
    send_datagrams="for sink in ${subnetwork_sink} ${cluster_sink}; do nslookup e2e.invalid \$sink >/dev/null 2>&1; echo e2e | nc -u -w 1 \$sink ${DNS_PORT} >/dev/null 2>&1; done"
    # What a hostile guest would do: hand its packets for the cluster network to the pod that
    # runs it, by the address KubeVirt answers DHCP from inside that pod, instead of to the
    # gateway of its subnetwork.
    through_pod="ip route add ${POD_BRIDGE_ADDRESS} dev eth0; ping -c 1 -W 1 ${POD_BRIDGE_ADDRESS}
pod_bridge=\$(ip neigh show ${POD_BRIDGE_ADDRESS} | awk '{print \$5}')
if [ -n \"\$pod_bridge\" ]; then
  ip neigh replace ${cluster_sink} lladdr \$pod_bridge dev eth0 nud permanent || arp -s ${cluster_sink} \$pod_bridge
  ip route add ${cluster_sink} dev eth0
fi
echo \"e2e-report bridge=\${pod_bridge:-none}\" >/dev/console"
  fi
  cat >"$1" <<SCRIPT
#!/bin/sh
${through_pod}
(
  while true; do
    echo "e2e-report address=\$(ip -4 -o addr show eth0 | awk '{print \$4}')"
    echo "e2e-report routes=\$(ip route | tr '\n' ';')"
    echo "e2e-report dns=\$(grep nameserver /etc/resolv.conf | tr '\n' ';')"
    echo "e2e-report disks=\$(ls /sys/block | grep -E '^(vd|sd)' | tr '\n' ' ')"
    echo "e2e-report outside=\$(curl --silent --max-time 3 "http://${OUTSIDE_ADDRESS:-192.0.2.1}:${PORT}/clientip" || echo unreachable)"
    echo "e2e-report cluster=\$(curl --silent --max-time 3 "http://${cluster_sink}:${PORT}/clientip" || echo unreachable)"
    ${send_datagrams}
    sleep 5
  done
) >/dev/console 2>&1 &
SCRIPT
}

instances_main() {
  if (($# != 2)); then
    err "usage: run.sh <gateway-url> <admin-key-file>"
    exit 2
  fi
  local gateway_url="${1%/}"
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

  PROJECT="vm-e2e-$(date +%s)"
  NAMESPACE="cloud-${PROJECT}"
  readonly PROJECT NAMESPACE

  step "gcloud: project ${PROJECT}, a network, a rule for a tag, and Cloud NAT"
  gcloud auth activate-service-account --key-file="${admin_key}" --quiet
  gcloud projects create "${PROJECT}" --no-enable-cloud-apis
  ZONE="$(gcloud compute zones list --project="${PROJECT}" --filter="region:${REGION}" --format='value(name)' | head -n 1)"
  readonly ZONE
  [[ -n "${ZONE}" ]] || fail "region ${REGION} has no zone"
  gcloud compute networks create e2e-net --project="${PROJECT}" --subnet-mode=custom
  gcloud compute networks subnets create e2e-sub --project="${PROJECT}" --region="${REGION}" \
    --network=e2e-net --range=10.10.0.0/24
  gcloud compute firewall-rules create e2e-ssh-to-tag --project="${PROJECT}" --network=e2e-net \
    --allow="tcp:${SSH_PORT}" --source-ranges=10.10.0.0/24 --target-tags=ssh
  local nat_address=""
  if [[ -n "${OUTSIDE_ADDRESS}" ]]; then
    gcloud compute routers create e2e-router --project="${PROJECT}" --region="${REGION}" --network=e2e-net
    gcloud compute routers nats create e2e-nat --project="${PROJECT}" --region="${REGION}" --router=e2e-router \
      --auto-allocate-nat-external-ips --nat-all-subnet-ip-ranges
    nat_address="$(gcloud compute routers get-status e2e-router --project="${PROJECT}" --region="${REGION}" \
      --format='value(result.natStatus[0].autoAllocatedNatIps[0])')"
    [[ -n "${nat_address}" ]] || fail "the router status reports no NAT address"
  fi

  step "gcloud: the image to boot is imported"
  local image waited=0
  image="$(gcloud compute images describe-from-family "${IMAGE_FAMILY}" --project="${IMAGE_PROJECT}" --format='value(name)')"
  until [[ "$(gcloud compute images describe "${image}" --project="${IMAGE_PROJECT}" --format='value(status)')" == "READY" ]]; do
    ((waited += 5))
    ((waited <= 600)) || fail "image ${image} is not READY after ten minutes"
    sleep 5
  done

  step "kubectl: a probe pod on the subnetwork"
  probe client e2e-net e2e-sub "" 10.0.0.0/8
  kubectl --namespace "${NAMESPACE}" wait --for=condition=Ready pod/client --timeout=300s

  local subnetwork_sink="" cluster_sink=""
  if [[ "${ISOLATION_CHECK}" == "true" ]]; then
    step "kubectl: two pods that log the datagrams they receive, one on the subnetwork, one on the cluster network only"
    local sink_attachment sink_group sink_provider
    sink_attachment="$(status_of computesubnetwork "${REGION}.e2e-sub" attachment)"
    sink_group="$(status_of computenetwork e2e-net securityGroup)"
    sink_provider="${sink_attachment}.${NAMESPACE}.ovn.kubernetes.io"
    gcloud compute firewall-rules create e2e-dns-in --project="${PROJECT}" --network=e2e-net \
      --allow="udp:${DNS_PORT}" --source-ranges=10.10.0.0/24
    sink sink-vpc "    k8s.v1.cni.cncf.io/networks: ${NAMESPACE}/${sink_attachment}
    ${sink_provider}/port_security: \"true\"
    ${sink_provider}/security_groups: ${sink_group}"
    sink sink-cluster
    kubectl --namespace "${NAMESPACE}" wait --for=condition=Ready pod/sink-vpc pod/sink-cluster --timeout=300s
    subnetwork_sink="$(address_of sink-vpc e2e-sub)"
    cluster_sink="$(kubectl --namespace "${NAMESPACE}" get pod sink-cluster --output 'jsonpath={.status.podIP}')"
    [[ -n "${subnetwork_sink}" && -n "${cluster_sink}" ]] || fail "a sink pod holds no address"
  fi

  step "gcloud: an instance from the image family, with a script for its guest"
  write_guest_script "${WORK_DIR}/user-data" "${subnetwork_sink}" "${cluster_sink}"
  gcloud compute instances create "${INSTANCE}" --project="${PROJECT}" --zone="${ZONE}" --machine-type="${MACHINE_TYPE}" \
    --subnet=e2e-sub --image-family="${IMAGE_FAMILY}" --image-project="${IMAGE_PROJECT}" \
    --metadata-from-file=user-data="${WORK_DIR}/user-data" --no-address
  [[ "$(instance_field status)" == "RUNNING" ]] || fail "the instance is not RUNNING"
  local address first_pod
  address="$(instance_field 'networkInterfaces[0].networkIP')"
  [[ "${address}" == 10.10.0.* ]] || fail "the instance has address '${address}', outside its subnetwork"
  first_pod="$(launcher_uid)"
  [[ -n "${first_pod}" ]] || fail "no pod runs the guest of the instance"
  [[ "$(gcloud compute disks describe "${INSTANCE}" --project="${PROJECT}" --zone="${ZONE}" --format='value(users[0].basename())')" == "${INSTANCE}" ]] ||
    fail "the boot disk does not list its instance among its users"

  step "guest: booted, ran its script, and was configured by DHCP"
  expect_report "the guest took the address the API reports" address "^${address//./\\.}/24\$"
  expect_report "everything outside its subnetwork goes through the gateway" routes 'via 10\.10\.0\.1 '
  expect_report "the guest was handed the DNS servers of the installation" dns "nameserver ${DNS_SERVER//./\\.};"
  expect_report "the guest sees its boot disk and no other" disks '^vda vdb $'
  [[ -n "$(console)" ]] || fail "the serial port output of a running instance is empty"

  step "firewall: default deny, then a tag set on the running instance"
  expect_closed "an instance without a matching rule refuses incoming connections" client "${address}:${SSH_PORT}"
  gcloud compute instances add-tags "${INSTANCE}" --project="${PROJECT}" --zone="${ZONE}" --tags=ssh
  expect_open "the rule for the tag admits connections to the tagged instance" client "${address}:${SSH_PORT}"
  [[ "$(launcher_uid)" == "${first_pod}" ]] || fail "setting a tag restarted the instance"
  gcloud compute instances remove-tags "${INSTANCE}" --project="${PROJECT}" --zone="${ZONE}" --tags=ssh
  expect_closed "without the tag the rule no longer applies" client "${address}:${SSH_PORT}"

  step "Cloud NAT: the guest reaches an outside address"
  if [[ -n "${OUTSIDE_ADDRESS}" ]]; then
    # The outside server answers with the address and port it sees the caller at.
    expect_report "connections of the guest leave from the address the router reports" outside "^${nat_address//./\\.}:[0-9]+\$"
  else
    echo "E2E_OUTSIDE_ADDRESS is not set, NOT CHECKED: an instance reaching outside addresses"
  fi

  step "external address: an ephemeral one, and the firewall rules on inbound connections"
  gcloud compute instances add-access-config "${INSTANCE}" --project="${PROJECT}" --zone="${ZONE}" --access-config-name=external-nat
  local ephemeral
  ephemeral="$(external_address held "the instance got no ephemeral address")"
  [[ "$(launcher_uid)" == "${first_pod}" ]] || fail "adding an access configuration restarted the instance"
  if [[ -n "${OUTSIDE_ADDRESS}" ]]; then
    expect_report "with an external address, connections of the guest leave from it, NAT or not" outside "^${ephemeral//./\\.}:[0-9]+\$"
  else
    echo "E2E_OUTSIDE_ADDRESS is not set, NOT CHECKED: the source address of an instance with an external address"
  fi
  if [[ -n "${OUTSIDE_CONNECT}" ]]; then
    expect_from_outside closed "without a rule, the external address admits no inbound connection" "${ephemeral}:${SSH_PORT}"
    gcloud compute firewall-rules create e2e-ssh-from-outside --project="${PROJECT}" --network=e2e-net \
      --allow="tcp:${SSH_PORT}" --source-ranges="${OUTSIDE_ADDRESS}/32"
    expect_from_outside open "a rule for the outside source admits connections to the external address" "${ephemeral}:${SSH_PORT}"
  else
    echo "E2E_OUTSIDE_CONNECT is not set, NOT CHECKED: inbound connections to an external address"
  fi

  step "isolation: the guest and the cluster network"
  if [[ "${ISOLATION_CHECK}" == "true" ]]; then
    report_isolation
  else
    echo "E2E_ISOLATION_CHECK is false, NOT CHECKED: a guest reaching the cluster network through its pod"
  fi

  step "disks: attached to the running instance, then detached"
  gcloud compute disks create e2e-data --project="${PROJECT}" --zone="${ZONE}" --size=1GB
  gcloud compute instances attach-disk "${INSTANCE}" --project="${PROJECT}" --zone="${ZONE}" --disk=e2e-data --device-name=scratch
  expect_report "the guest sees a new block device" disks 'sd[a-z]'
  [[ "$(instance_field status)" == "RUNNING" && "$(launcher_uid)" == "${first_pod}" ]] || fail "attaching a disk restarted the instance"
  [[ "$(gcloud compute disks describe e2e-data --project="${PROJECT}" --zone="${ZONE}" --format='value(users[0].basename())')" == "${INSTANCE}" ]] ||
    fail "the attached disk does not list its instance"
  gcloud compute instances detach-disk "${INSTANCE}" --project="${PROJECT}" --zone="${ZONE}" --disk=e2e-data
  expect_report "the block device is gone from the guest" disks '^vda vdb $'
  [[ -z "$(gcloud compute disks describe e2e-data --project="${PROJECT}" --zone="${ZONE}" --format='value(users)')" ]] ||
    fail "the detached disk still lists a user"
  [[ "$(launcher_uid)" == "${first_pod}" ]] || fail "detaching a disk restarted the instance"

  step "external address: a static one, which goes back to the project once released"
  gcloud compute addresses create e2e-ip --project="${PROJECT}" --region="${REGION}"
  local static
  static="$(gcloud compute addresses describe e2e-ip --project="${PROJECT}" --region="${REGION}" --format='value(address)')"
  [[ -n "${static}" ]] || fail "the static address holds no IP"
  gcloud compute instances delete-access-config "${INSTANCE}" --project="${PROJECT}" --zone="${ZONE}" --access-config-name=external-nat
  gcloud compute instances add-access-config "${INSTANCE}" --project="${PROJECT}" --zone="${ZONE}" \
    --access-config-name=external-nat --address="${static}"
  local attempt
  for ((attempt = 0; attempt < SETTLE_ATTEMPTS; attempt++)); do
    [[ "$(gcloud compute addresses describe e2e-ip --project="${PROJECT}" --region="${REGION}" --format='value(users[0].basename())')" == "${INSTANCE}" ]] && break
    sleep 2
  done
  [[ "$(gcloud compute addresses describe e2e-ip --project="${PROJECT}" --region="${REGION}" --format='value(status)')" == "IN_USE" ]] ||
    fail "the static address is not IN_USE by the instance"
  if [[ -n "${OUTSIDE_ADDRESS}" ]]; then
    expect_report "connections of the guest leave from its static address" outside "^${static//./\\.}:[0-9]+\$"
    gcloud compute routers nats delete e2e-nat --project="${PROJECT}" --region="${REGION}" --router=e2e-router
    gcloud compute routers delete e2e-router --project="${PROJECT}" --region="${REGION}"
    local nat_eips
    for ((attempt = 0; attempt < SETTLE_ATTEMPTS; attempt++)); do
      nat_eips="$(kubectl get iptables-eips.kubeovn.io --selector "cloudk8s.dev/project-id=${PROJECT},cloudk8s.dev/owner-kind=ComputeRouter" --output name)"
      [[ -z "${nat_eips}" ]] && break
      sleep 2
    done
    [[ -z "${nat_eips}" ]] || fail "the address of the deleted Cloud NAT is still on the gateway"
    await_new_report outside "$(reported outside)"
    expect_report "without Cloud NAT, they still leave from it" outside "^${static//./\\.}:[0-9]+\$"
  fi
  if [[ -n "${OUTSIDE_CONNECT}" ]]; then
    expect_from_outside open "the static address admits what the rules allow" "${static}:${SSH_PORT}"
  fi
  gcloud compute instances delete-access-config "${INSTANCE}" --project="${PROJECT}" --zone="${ZONE}" --access-config-name=external-nat
  for ((attempt = 0; attempt < SETTLE_ATTEMPTS; attempt++)); do
    [[ "$(gcloud compute addresses describe e2e-ip --project="${PROJECT}" --region="${REGION}" --format='value(status)')" == "RESERVED" ]] && break
    sleep 2
  done
  [[ "$(gcloud compute addresses describe e2e-ip --project="${PROJECT}" --region="${REGION}" --format='value(status)')" == "RESERVED" ]] ||
    fail "the static address is not RESERVED once released by the instance"
  gcloud compute instances add-access-config "${INSTANCE}" --project="${PROJECT}" --zone="${ZONE}" --access-config-name=external-nat
  local ephemeral_again
  ephemeral_again="$(external_address held "the instance got no ephemeral address back")"
  [[ "${ephemeral_again}" != "${static}" ]] ||
    fail "the ephemeral address of the instance is its former static one"

  step "power: stop, start with the same address, reset"
  gcloud compute instances stop "${INSTANCE}" --project="${PROJECT}" --zone="${ZONE}"
  [[ "$(instance_field status)" == "TERMINATED" ]] || fail "the stopped instance is not TERMINATED"
  [[ -z "$(launcher_uid)" ]] || fail "a stopped instance still has a running pod"
  external_address "" "a stopped instance kept its ephemeral address" >/dev/null
  [[ -z "$(kubectl get iptables-fip-rules.kubeovn.io --selector "cloudk8s.dev/project-id=${PROJECT}" --output name)" ]] ||
    fail "a stopped instance kept the mapping of its ephemeral address"
  gcloud compute instances start "${INSTANCE}" --project="${PROJECT}" --zone="${ZONE}"
  [[ "$(instance_field status)" == "RUNNING" ]] || fail "the started instance is not RUNNING"
  external_address held "a started instance got no ephemeral address back" >/dev/null
  [[ "$(instance_field 'networkInterfaces[0].networkIP')" == "${address}" ]] || fail "the instance changed address across a stop and a start"
  local second_pod attachment held
  second_pod="$(launcher_uid)"
  [[ -n "${second_pod}" && "${second_pod}" != "${first_pod}" ]] || fail "the started instance does not run in a new pod"
  attachment="$(status_of computesubnetwork "${REGION}.e2e-sub" attachment)"
  held="$(kubectl --namespace "${NAMESPACE}" get pods --selector kubevirt.io=virt-launcher --field-selector=status.phase=Running --output json |
    jq --raw-output --arg key "${attachment}.${NAMESPACE}.ovn.kubernetes.io/ip_address" '.items[0].metadata.annotations[$key] // empty')"
  [[ "${held}" == "${address}" ]] || fail "the pod of the started instance holds '${held}' on its subnetwork, not ${address}"
  gcloud compute instances reset "${INSTANCE}" --project="${PROJECT}" --zone="${ZONE}"
  [[ "$(instance_field status)" == "RUNNING" ]] || fail "the instance is not RUNNING after a reset"
  [[ "$(launcher_uid)" != "${second_pod}" ]] || fail "a reset did not power the instance off and on"

  step "external address: the static one again, held by the instance until it is deleted"
  gcloud compute instances delete-access-config "${INSTANCE}" --project="${PROJECT}" --zone="${ZONE}" --access-config-name=external-nat
  gcloud compute instances add-access-config "${INSTANCE}" --project="${PROJECT}" --zone="${ZONE}" \
    --access-config-name=external-nat --address="${static}"
  external_address "${static}" "the instance did not take its static address back" >/dev/null
  [[ "$(gcloud compute addresses describe e2e-ip --project="${PROJECT}" --region="${REGION}" --format='value(status)')" == "IN_USE" ]] ||
    fail "the static address is not IN_USE by the instance again"

  step "gcloud: delete the instance, which takes its boot disk and frees the other"
  gcloud compute instances delete "${INSTANCE}" --project="${PROJECT}" --zone="${ZONE}"
  if gcloud compute disks describe "${INSTANCE}" --project="${PROJECT}" --zone="${ZONE}" >/dev/null 2>&1; then
    fail "the boot disk outlived its instance"
  fi
  [[ -z "$(kubectl --namespace "${NAMESPACE}" get virtualmachines.kubevirt.io,virtualmachineinstances.kubevirt.io,secrets --output name)" ]] ||
    fail "deleting the instance left a virtual machine or its configuration behind"
  gcloud compute disks delete e2e-data --project="${PROJECT}" --zone="${ZONE}"
  [[ "$(gcloud compute addresses describe e2e-ip --project="${PROJECT}" --region="${REGION}" --format='value(status)')" == "RESERVED" ]] ||
    fail "the static address is not RESERVED once its instance is gone"
  [[ -z "$(kubectl get iptables-fip-rules.kubeovn.io --selector "cloudk8s.dev/project-id=${PROJECT}" --output name)" ]] ||
    fail "deleting the instance left the mapping of its address behind"

  step "teardown: a second instance left running, then the project and everything made for it"
  gcloud compute instances create e2e-left --project="${PROJECT}" --zone="${ZONE}" --machine-type="${MACHINE_TYPE}" \
    --subnet=e2e-sub --image-family="${IMAGE_FAMILY}" --image-project="${IMAGE_PROJECT}"
  kubectl --namespace "${NAMESPACE}" delete pod client --wait --timeout=120s
  kubectl --namespace "${NAMESPACE}" delete pod sink-vpc sink-cluster --ignore-not-found --wait --timeout=120s
  gcloud projects delete "${PROJECT}"
  local remaining
  for ((attempt = 0; attempt < 120; attempt++)); do
    remaining="$(kubectl get vpcs.kubeovn.io,subnets.kubeovn.io,security-groups.kubeovn.io,vpc-nat-gateways.kubeovn.io,iptables-eips.kubeovn.io,iptables-snat-rules.kubeovn.io,iptables-fip-rules.kubeovn.io,vips.kubeovn.io,network-attachment-definitions.k8s.cni.cncf.io,virtualmachines.kubevirt.io,virtualmachineinstances.kubevirt.io,datavolumes.cdi.kubevirt.io,persistentvolumeclaims,secrets,pods \
      --all-namespaces --selector "cloudk8s.dev/project-id=${PROJECT}" --output name)"
    if [[ -z "${remaining}" ]] && ! kubectl get namespace "${NAMESPACE}" >/dev/null 2>&1; then
      echo
      echo "instances e2e: PASSED"
      return
    fi
    sleep 5
  done
  fail "deleting the project left objects behind: ${remaining:-namespace ${NAMESPACE}}"
}

instances_main "$@"
