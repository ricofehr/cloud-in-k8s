#!/usr/bin/env bash
#
# End-to-end check of a gcp-in-k8s gateway with the real Google tooling: gcloud and Terraform
# create a project, service accounts, keys and IAM bindings, then networks, subnetworks,
# firewall rules and a router with Cloud NAT; denied calls are asserted, and everything is torn
# down.
#
# Usage: run.sh <gateway-url> <admin-key-file>
#
# Environment:
#   TF_BIN               Terraform-compatible binary (default: terraform).
#   GATEWAY_LOG_CMD      Command printing the gateway logs. When set, the run fails if the
#                        gateway logged a call it does not implement.
#   E2E_NETWORK_BACKEND  "true" when the installation has a network backend. Otherwise the
#                        suite checks that networking calls are answered as not supported.
#   E2E_REGION           Region of the installation to use (default: us-central1).

set -euo pipefail

readonly TF_BIN="${TF_BIN:-terraform}"
readonly NETWORK_BACKEND="${E2E_NETWORK_BACKEND:-false}"
readonly REGION="${E2E_REGION:-us-central1}"

err() {
  echo "e2e: $*" >&2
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
# Activates a service account key in the isolated gcloud configuration.
# Arguments:
#   Path of the key file.
#######################################
activate() {
  gcloud auth activate-service-account --key-file="$1" --quiet
}

#######################################
# Runs Terraform in the working copy of the test configuration.
# Globals:
#   TF_BIN, WORK_DIR
# Arguments:
#   Terraform arguments.
#######################################
tf() {
  "${TF_BIN}" -chdir="${WORK_DIR}/terraform" "$@"
}

#######################################
# Fails, showing the plan, when Terraform would still change something.
# Arguments:
#   What was just applied, then extra Terraform arguments.
#######################################
expect_empty_plan() {
  local what="$1" plan
  shift
  if ! plan="$(tf plan -input=false -no-color -detailed-exitcode "$@" 2>&1)"; then
    echo "${plan}" >&2
    fail "terraform plan is not empty after ${what}"
  fi
}

#######################################
# Fails when the gateway logged a call to a route it does not implement.
# Globals:
#   GATEWAY_LOG_CMD
#######################################
check_unmatched_routes() {
  if [[ -z "${GATEWAY_LOG_CMD:-}" ]]; then
    echo "GATEWAY_LOG_CMD is not set, skipping the unmatched-route check"
    return
  fi
  local unmatched
  unmatched="$(bash -c "${GATEWAY_LOG_CMD}" | grep '"unmatched route"' || true)"
  if [[ -n "${unmatched}" ]]; then
    err "the clients called routes the gateway does not implement:"
    echo "${unmatched}" >&2
    fail "unmatched routes"
  fi
}

#######################################
# Fails unless a command is refused for lack of permission.
# Arguments:
#   What is attempted, then the command.
#######################################
expect_denied() {
  local what="$1" output
  shift
  if output="$("$@" 2>&1)"; then
    fail "${what}: the call was allowed"
  fi
  # gcloud turns a 403 into its own sentence, or shows only the message of the error.
  grep -qE 'PERMISSION_DENIED|does not have permission|permission "[a-zA-Z.]+" denied' <<<"${output}" ||
    fail "${what}: expected a permission error, got: ${output}"
}

#######################################
# Creates a service account bound to one role, and its key file.
# Arguments:
#   Project, account id, role, path of the key file to write.
#######################################
account_with_role() {
  local project="$1" account="$2" role="$3" key_file="$4"
  local email="${account}@${project}.iam.gserviceaccount.com"
  gcloud iam service-accounts create "${account}" --project="${project}"
  gcloud projects add-iam-policy-binding "${project}" \
    --member="serviceAccount:${email}" --role="${role}" --condition=None >/dev/null
  gcloud iam service-accounts keys create "${key_file}" --iam-account="${email}"
}

#######################################
# Regions and zones, which every installation serves.
# Globals:
#   REGION
# Arguments:
#   Project.
#######################################
check_locations() {
  local project="$1"
  step "gcloud: regions and zones"
  grep -qx "${REGION}" <<<"$(gcloud compute regions list --project="${project}" --format='value(name)')" ||
    fail "region ${REGION} is missing from the list"
  [[ "$(gcloud compute regions describe "${REGION}" --project="${project}" --format='value(status)')" == "UP" ]] ||
    fail "region ${REGION} is not UP"
  local zone
  zone="$(gcloud compute zones list --project="${project}" --filter="region:${REGION}" --format='value(name)' | head -n 1)"
  [[ -n "${zone}" ]] || fail "region ${REGION} has no zone"
  [[ "$(gcloud compute zones describe "${zone}" --project="${project}" --format='value(status)')" == "UP" ]] ||
    fail "zone ${zone} is not UP"
}

#######################################
# Without a network backend, networking calls are refused as not supported.
# Arguments:
#   Project.
#######################################
check_networking_unsupported() {
  local project="$1" output
  step "gcloud: networking is answered as not supported"
  if output="$(gcloud compute networks create e2e-net --project="${project}" --subnet-mode=custom 2>&1)"; then
    fail "a network was created on an installation without a network backend"
  fi
  grep -q 'no network backend' <<<"${output}" || fail "expected the missing backend to be named, got: ${output}"
}

#######################################
# Networks, subnetworks, firewall rules and a router with Cloud NAT, with gcloud.
# Globals:
#   REGION, WORK_DIR
# Arguments:
#   Project, key file of its owner.
#######################################
check_networking() {
  local project="$1" owner_key="$2"

  step "gcloud: networks and subnetworks"
  [[ -z "$(gcloud compute networks list --project="${project}" --format='value(name)')" ]] ||
    fail "a new project already has a network"
  gcloud compute networks create e2e-auto --project="${project}"
  grep -q . <<<"$(gcloud compute networks subnets describe e2e-auto --project="${project}" --region="${REGION}" --format='value(ipCidrRange)')" ||
    fail "the auto mode network has no subnetwork in ${REGION}"
  gcloud compute networks create e2e-net --project="${project}" --subnet-mode=custom --description="End to end"
  gcloud compute networks subnets create e2e-sub --project="${project}" --region="${REGION}" \
    --network=e2e-net --range=10.10.0.0/24
  [[ "$(gcloud compute networks subnets describe e2e-sub --project="${project}" --region="${REGION}" --format='value(gatewayAddress)')" == "10.10.0.1" ]] ||
    fail "the subnetwork gateway is not the first address of its range"
  grep -qx e2e-sub <<<"$(gcloud compute networks subnets list --project="${project}" --network=e2e-net --format='value(name)')" ||
    fail "the subnetwork is missing from the list"
  if gcloud compute networks subnets create e2e-overlap --project="${project}" --region="${REGION}" \
    --network=e2e-net --range=10.10.0.128/25 >/dev/null 2>&1; then
    fail "an overlapping subnetwork was created"
  fi

  step "gcloud: firewall rules"
  gcloud compute firewall-rules create e2e-allow-ssh --project="${project}" --network=e2e-net \
    --allow=tcp:22 --source-ranges=10.10.0.0/24
  gcloud compute firewall-rules create e2e-deny-web --project="${project}" --network=e2e-net \
    --action=deny --rules=tcp:80,tcp:8080-8090 --priority=900 --source-tags=batch --target-tags=web
  gcloud compute firewall-rules update e2e-allow-ssh --project="${project}" --source-ranges=10.20.0.0/24
  [[ "$(gcloud compute firewall-rules describe e2e-allow-ssh --project="${project}" --format='value(sourceRanges)')" == "10.20.0.0/24" ]] ||
    fail "the firewall rule was not updated"
  [[ "$(gcloud compute firewall-rules describe e2e-allow-ssh --project="${project}" --format='value(allowed[0].ports[0])')" == "22" ]] ||
    fail "updating a firewall rule lost its other fields"
  [[ "$(gcloud compute firewall-rules list --project="${project}" --format='value(name)' | wc -l)" -eq 2 ]] ||
    fail "expected two firewall rules"
  if gcloud compute networks delete e2e-net --project="${project}" >/dev/null 2>&1; then
    fail "a network in use was deleted"
  fi

  step "gcloud: router and Cloud NAT"
  gcloud compute routers create e2e-router --project="${project}" --region="${REGION}" --network=e2e-net
  gcloud compute routers nats create e2e-nat --project="${project}" --region="${REGION}" --router=e2e-router \
    --auto-allocate-nat-external-ips --nat-all-subnet-ip-ranges
  [[ "$(gcloud compute routers nats describe e2e-nat --project="${project}" --region="${REGION}" --router=e2e-router --format='value(name)')" == "e2e-nat" ]] ||
    fail "the NAT is missing from its router"
  gcloud compute routers nats update e2e-nat --project="${project}" --region="${REGION}" --router=e2e-router \
    --nat-custom-subnet-ip-ranges=e2e-sub
  [[ "$(gcloud compute routers nats describe e2e-nat --project="${project}" --region="${REGION}" --router=e2e-router --format='value(sourceSubnetworkIpRangesToNat)')" == "LIST_OF_SUBNETWORKS" ]] ||
    fail "the NAT was not limited to the listed subnetwork"
  [[ "$(gcloud compute routers nats describe e2e-nat --project="${project}" --region="${REGION}" --router=e2e-router --format='value(subnetworks[0].sourceIpRangesToNat[0])')" == "PRIMARY_IP_RANGE" ]] ||
    fail "the listed subnetwork does not come back with the range option gcloud wrote"
  grep -q . <<<"$(gcloud compute routers get-status e2e-router --project="${project}" --region="${REGION}" --format='value(result.natStatus[0].autoAllocatedNatIps[0])')" ||
    fail "the router status does not report the address of the NAT"

  step "gcloud: the networking roles"
  local network_admin_key="${WORK_DIR}/network-admin.json" security_admin_key="${WORK_DIR}/security-admin.json"
  account_with_role "${project}" e2e-netadmin roles/compute.networkAdmin "${network_admin_key}"
  account_with_role "${project}" e2e-secadmin roles/compute.securityAdmin "${security_admin_key}"
  activate "${network_admin_key}"
  gcloud compute networks subnets create e2e-sub-b --project="${project}" --region="${REGION}" \
    --network=e2e-net --range=10.10.1.0/24
  expect_denied "a network administrator creating a firewall rule" \
    gcloud compute firewall-rules create e2e-intruder --project="${project}" --network=e2e-net --allow=tcp:1
  activate "${security_admin_key}"
  gcloud compute firewall-rules create e2e-allow-dns --project="${project}" --network=e2e-net --allow=udp:53
  expect_denied "a security administrator creating a subnetwork" \
    gcloud compute networks subnets create e2e-intruder --project="${project}" --region="${REGION}" \
    --network=e2e-net --range=10.10.9.0/24
  activate "${owner_key}"
}

#######################################
# Removes what check_networking created.
# Globals:
#   REGION
# Arguments:
#   Project.
#######################################
remove_networking() {
  local project="$1"
  step "gcloud: delete the router, the firewall rules, the subnetworks and the networks"
  gcloud compute routers nats delete e2e-nat --project="${project}" --region="${REGION}" --router=e2e-router
  gcloud compute routers delete e2e-router --project="${project}" --region="${REGION}"
  # Several resources per command: gcloud sends them in one batch request.
  gcloud compute firewall-rules delete e2e-allow-ssh e2e-deny-web e2e-allow-dns --project="${project}"
  gcloud compute networks subnets delete e2e-sub e2e-sub-b --project="${project}" --region="${REGION}"
  gcloud compute networks delete e2e-net e2e-auto --project="${project}"
  [[ -z "$(gcloud compute networks list --project="${project}" --format='value(name)')" ]] ||
    fail "networks remain after their deletion"
}

main() {
  if (($# != 2)); then
    err "usage: run.sh <gateway-url> <admin-key-file>"
    exit 2
  fi
  local gateway_url="${1%/}"
  local admin_key
  admin_key="$(cd "$(dirname "$2")" && pwd)/$(basename "$2")"
  local script_dir
  script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

  WORK_DIR="$(mktemp -d)"
  readonly WORK_DIR
  trap 'rm -rf "${WORK_DIR}"' EXIT
  cp -R "${script_dir}/terraform" "${WORK_DIR}/terraform"

  # An isolated gcloud configuration: the caller's own accounts and settings are never touched.
  export CLOUDSDK_CONFIG="${WORK_DIR}/gcloud"
  export CLOUDSDK_CORE_DISABLE_PROMPTS=1
  export CLOUDSDK_CORE_DISABLE_USAGE_REPORTING=true
  export CLOUDSDK_COMPONENT_MANAGER_DISABLE_UPDATE_CHECK=true
  export CLOUDSDK_API_ENDPOINT_OVERRIDES_IAM="${gateway_url}/iam/"
  export CLOUDSDK_API_ENDPOINT_OVERRIDES_CLOUDRESOURCEMANAGER="${gateway_url}/cloudresourcemanager/"
  export CLOUDSDK_API_ENDPOINT_OVERRIDES_COMPUTE="${gateway_url}/compute/v1/"

  local project
  project="e2e-$(date +%s)"
  local owner="e2e-owner@${project}.iam.gserviceaccount.com"
  local owner_key="${WORK_DIR}/owner.json"
  local viewer_key="${WORK_DIR}/viewer.json"

  step "gcloud: authenticate as the platform administrator"
  activate "${admin_key}"

  step "gcloud: create project ${project}"
  gcloud projects create "${project}" --name="End to end" --labels=purpose=e2e --no-enable-cloud-apis
  [[ "$(gcloud projects describe "${project}" --format='value(lifecycleState)')" == "ACTIVE" ]] ||
    fail "the project is not ACTIVE"
  grep -qx "${project}" <<<"$(gcloud projects list --format='value(projectId)')" ||
    fail "the project is missing from the list"

  step "gcloud: create the owner service account, its key and its binding"
  gcloud iam service-accounts create e2e-owner --project="${project}" --display-name="E2E owner"
  gcloud projects add-iam-policy-binding "${project}" \
    --member="serviceAccount:${owner}" --role=roles/owner --condition=None >/dev/null
  gcloud iam service-accounts keys create "${owner_key}" --iam-account="${owner}"
  grep -qx roles/viewer <<<"$(gcloud iam roles describe roles/viewer --format='value(name)')" ||
    fail "roles/viewer is missing from the catalogue"

  activate "${owner_key}"
  check_locations "${project}"
  if [[ "${NETWORK_BACKEND}" == "true" ]]; then
    check_networking "${project}" "${owner_key}"
  else
    check_networking_unsupported "${project}"
  fi

  step "terraform: create a viewer account, its key and its bindings as the owner"
  export TF_VAR_gateway_url="${gateway_url}"
  export TF_VAR_credentials_file="${owner_key}"
  export TF_VAR_project="${project}"
  export TF_VAR_region="${REGION}"
  export TF_VAR_network_backend="${NETWORK_BACKEND}"
  export TF_IN_AUTOMATION=1
  tf init -input=false -no-color >/dev/null
  tf apply -input=false -auto-approve -no-color
  expect_empty_plan "apply"
  if [[ "${NETWORK_BACKEND}" == "true" ]]; then
    step "terraform: change a firewall rule in place"
    tf apply -input=false -auto-approve -no-color -var web_port=8443
    expect_empty_plan "the firewall rule was changed" -var web_port=8443
    [[ "$(gcloud compute firewall-rules describe tf-allow-web --project="${project}" --format='value(allowed[0].ports[0])')" == "8443" ]] ||
      fail "terraform did not change the firewall rule"
  fi
  tf output -raw viewer_key | base64 --decode >"${viewer_key}"
  local viewer
  viewer="$(tf output -raw viewer_email)"

  step "gcloud: the viewer can read and cannot write"
  activate "${viewer_key}"
  grep -qx "${viewer}" <<<"$(gcloud iam service-accounts list --project="${project}" --format='value(email)')" ||
    fail "the viewer cannot list service accounts"
  expect_denied "a viewer creating a service account" \
    gcloud iam service-accounts create intruder --project="${project}"
  if [[ "${NETWORK_BACKEND}" == "true" ]]; then
    grep -qx e2e-net <<<"$(gcloud compute networks list --project="${project}" --format='value(name)')" ||
      fail "the viewer cannot list networks"
    expect_denied "a viewer creating a network" \
      gcloud compute networks create intruder --project="${project}" --subnet-mode=custom
  fi

  step "gcloud: a deleted key stops working"
  activate "${owner_key}"
  local viewer_key_id
  viewer_key_id="$(gcloud iam service-accounts keys list --iam-account="${viewer}" --format='value(name)' | head -n 1)"
  gcloud iam service-accounts keys delete "${viewer_key_id}" --iam-account="${viewer}"
  if activate "${viewer_key}" 2>/dev/null &&
    gcloud iam service-accounts list --project="${project}" >/dev/null 2>&1; then
    fail "a deleted key still authenticates"
  fi

  step "terraform: destroy"
  activate "${owner_key}"
  tf destroy -input=false -auto-approve -no-color
  if [[ "${NETWORK_BACKEND}" == "true" ]]; then
    remove_networking "${project}"
  fi

  step "gcloud: delete the project"
  activate "${admin_key}"
  gcloud projects delete "${project}"

  step "gateway: no unmatched route"
  check_unmatched_routes

  echo
  echo "e2e: PASSED"
}

main "$@"
