#!/usr/bin/env bash
#
# End-to-end check of a gcp-in-k8s gateway with the real Google tooling: gcloud and Terraform
# create a project, service accounts, keys and IAM bindings, then networks, subnetworks,
# firewall rules and a router with Cloud NAT, then disks from the public images; denied calls
# are asserted, and everything is torn down.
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
#   E2E_COMPUTE_BACKEND  "true" when the installation has a compute backend. Otherwise the
#                        suite checks that disk calls are answered as not supported.
#   E2E_IMAGE_PROJECT    Image project to create disks from (default: debian-cloud).
#   E2E_IMAGE_FAMILY     Image family of that project to create disks from (default: debian-12).
#   E2E_EXPANDABLE_DISK_TYPE
#                        A disk type the installation declares expandable. When set, the suite
#                        grows a disk of that type; it always checks that a disk of type
#                        pd-standard is resized or refused as the installation declares.

set -euo pipefail

readonly TF_BIN="${TF_BIN:-terraform}"
readonly NETWORK_BACKEND="${E2E_NETWORK_BACKEND:-false}"
readonly REGION="${E2E_REGION:-us-central1}"
readonly COMPUTE_BACKEND="${E2E_COMPUTE_BACKEND:-false}"
readonly IMAGE_PROJECT="${E2E_IMAGE_PROJECT:-debian-cloud}"
readonly IMAGE_FAMILY="${E2E_IMAGE_FAMILY:-debian-12}"
readonly EXPANDABLE_DISK_TYPE="${E2E_EXPANDABLE_DISK_TYPE:-}"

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
  ZONE="$(gcloud compute zones list --project="${project}" --filter="region:${REGION}" --format='value(name)' | head -n 1)"
  readonly ZONE
  [[ -n "${ZONE}" ]] || fail "region ${REGION} has no zone"
  [[ "$(gcloud compute zones describe "${ZONE}" --project="${project}" --format='value(status)')" == "UP" ]] ||
    fail "zone ${ZONE} is not UP"
}

#######################################
# Without a compute backend, disk calls are refused as not supported.
# Globals:
#   ZONE
# Arguments:
#   Project.
#######################################
check_storage_unsupported() {
  local project="$1" output
  step "gcloud: disks are answered as not supported"
  if output="$(gcloud compute disks create e2e-data --project="${project}" --zone="${ZONE}" --size=10GB 2>&1)"; then
    fail "a disk was created on an installation without a compute backend"
  fi
  grep -q 'no compute backend' <<<"${output}" || fail "expected the missing backend to be named, got: ${output}"
}

#######################################
# Describes a field of a disk.
# Globals:
#   ZONE
# Arguments:
#   Project, disk, gcloud format expression.
#######################################
disk_field() {
  gcloud compute disks describe "$2" --project="$1" --zone="${ZONE}" --format="value($3)"
}

#######################################
# Images, machine types, disk types and disks, with gcloud.
# Globals:
#   ZONE, IMAGE_PROJECT, IMAGE_FAMILY, EXPANDABLE_DISK_TYPE
# Arguments:
#   Project.
#######################################
check_storage() {
  local project="$1" image output

  step "gcloud: public images, read from their image project"
  image="$(gcloud compute images describe-from-family "${IMAGE_FAMILY}" --project="${IMAGE_PROJECT}" --format='value(name)')"
  [[ -n "${image}" ]] || fail "family ${IMAGE_FAMILY} of ${IMAGE_PROJECT} resolves to no image"
  grep -qxF "${image}" <<<"$(gcloud compute images list --project="${IMAGE_PROJECT}" --no-standard-images --format='value(name)')" ||
    fail "image ${image} is missing from the list of ${IMAGE_PROJECT}"
  local waited=0
  until [[ "$(gcloud compute images describe "${image}" --project="${IMAGE_PROJECT}" --format='value(status)')" == "READY" ]]; do
    ((waited += 5))
    ((waited <= 600)) || fail "image ${image} is not READY after ten minutes"
    sleep 5
  done
  if gcloud compute images delete "${image}" --project="${IMAGE_PROJECT}" >/dev/null 2>&1; then
    fail "a public image was deleted through the API"
  fi

  step "gcloud: machine types and disk types"
  grep -qx e2-micro <<<"$(gcloud compute machine-types list --project="${project}" --zones="${ZONE}" --format='value(name)')" ||
    fail "machine type e2-micro is missing from zone ${ZONE}"
  [[ "$(gcloud compute machine-types describe e2-micro --project="${project}" --zone="${ZONE}" --format='value(guestCpus)')" == "2" ]] ||
    fail "machine type e2-micro does not report 2 vCPUs"
  grep -qx pd-standard <<<"$(gcloud compute disk-types list --project="${project}" --zones="${ZONE}" --format='value(name)')" ||
    fail "disk type pd-standard is missing from zone ${ZONE}"

  step "gcloud: disks, blank and from an image family"
  gcloud compute disks create e2e-data --project="${project}" --zone="${ZONE}" --size=10GB --type=pd-standard \
    --labels=purpose=e2e --description="End to end"
  [[ "$(disk_field "${project}" e2e-data status)" == "READY" ]] || fail "the blank disk is not READY"
  [[ "$(disk_field "${project}" e2e-data sizeGb)" == "10" ]] || fail "the blank disk does not hold 10 GB"
  gcloud compute disks create e2e-boot --project="${project}" --zone="${ZONE}" \
    --image-family="${IMAGE_FAMILY}" --image-project="${IMAGE_PROJECT}"
  [[ "$(disk_field "${project}" e2e-boot status)" == "READY" ]] || fail "the disk created from an image is not READY"
  [[ "$(disk_field "${project}" e2e-boot 'sourceImage.basename()')" == "${image}" ]] ||
    fail "the disk does not name the image its family resolved to"
  [[ "$(gcloud compute disks list --project="${project}" --format='value(name)' | wc -l)" -eq 2 ]] ||
    fail "expected two disks in the project"

  step "gcloud: labels and resize"
  gcloud compute disks add-labels e2e-data --project="${project}" --zone="${ZONE}" --labels=team=storage
  [[ "$(disk_field "${project}" e2e-data labels.team)" == "storage" && "$(disk_field "${project}" e2e-data labels.purpose)" == "e2e" ]] ||
    fail "the labels of the disk were not updated"
  if output="$(gcloud compute disks resize e2e-data --project="${project}" --zone="${ZONE}" --size=5GB 2>&1)"; then
    fail "a disk was shrunk"
  fi
  if [[ "${EXPANDABLE_DISK_TYPE}" == "pd-standard" ]]; then
    gcloud compute disks resize e2e-data --project="${project}" --zone="${ZONE}" --size=20GB
    [[ "$(disk_field "${project}" e2e-data sizeGb)" == "20" ]] || fail "the disk was not resized"
  else
    if output="$(gcloud compute disks resize e2e-data --project="${project}" --zone="${ZONE}" --size=20GB 2>&1)"; then
      fail "a disk of a type that is not declared expandable was resized"
    fi
    grep -q 'cannot be resized' <<<"${output}" || fail "expected the resize to be refused for its disk type, got: ${output}"
  fi
  if [[ -n "${EXPANDABLE_DISK_TYPE}" && "${EXPANDABLE_DISK_TYPE}" != "pd-standard" ]]; then
    gcloud compute disks create e2e-grow --project="${project}" --zone="${ZONE}" --size=10GB --type="${EXPANDABLE_DISK_TYPE}"
    gcloud compute disks resize e2e-grow --project="${project}" --zone="${ZONE}" --size=20GB
    [[ "$(disk_field "${project}" e2e-grow sizeGb)" == "20" ]] || fail "the expandable disk was not resized"
    gcloud compute disks delete e2e-grow --project="${project}" --zone="${ZONE}"
  fi

  step "gcloud: refusals"
  if output="$(gcloud compute disks create e2e-huge --project="${project}" --zone="${ZONE}" --size=60000GB 2>&1)"; then
    fail "a disk larger than the maximum was created"
  fi
  if output="$(gcloud compute disks create e2e-snap --project="${project}" --zone="${ZONE}" --source-snapshot=e2e-none 2>&1)"; then
    fail "a disk was created from a snapshot"
  fi
}

#######################################
# Deletes what check_storage created.
# Globals:
#   ZONE
# Arguments:
#   Project.
#######################################
remove_storage() {
  local project="$1"
  step "gcloud: delete the disks"
  gcloud compute disks delete e2e-data e2e-boot --project="${project}" --zone="${ZONE}"
  [[ -z "$(gcloud compute disks list --project="${project}" --format='value(name)')" ]] ||
    fail "disks remain after deletion"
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
  if [[ "${COMPUTE_BACKEND}" == "true" ]]; then
    check_storage "${project}"
  else
    check_storage_unsupported "${project}"
  fi

  step "terraform: create a viewer account, its key and its bindings as the owner"
  export TF_VAR_gateway_url="${gateway_url}"
  export TF_VAR_credentials_file="${owner_key}"
  export TF_VAR_project="${project}"
  export TF_VAR_region="${REGION}"
  export TF_VAR_network_backend="${NETWORK_BACKEND}"
  export TF_VAR_compute_backend="${COMPUTE_BACKEND}"
  export TF_VAR_zone="${ZONE}"
  export TF_VAR_image_project="${IMAGE_PROJECT}"
  export TF_VAR_image_family="${IMAGE_FAMILY}"
  export TF_VAR_disk_type="${EXPANDABLE_DISK_TYPE:-pd-standard}"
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
  if [[ "${COMPUTE_BACKEND}" == "true" ]]; then
    [[ "$(disk_field "${project}" tf-boot status)" == "READY" ]] || fail "terraform's disk is not READY"
    [[ "$(disk_field "${project}" tf-boot labels.managed_by)" == "terraform" ]] || fail "terraform's disk lacks its label"
    if [[ -n "${EXPANDABLE_DISK_TYPE}" ]]; then
      step "terraform: grow and relabel a disk in place"
      tf apply -input=false -auto-approve -no-color -var disk_size=20 -var disk_tier=gold
      expect_empty_plan "the disk was grown" -var disk_size=20 -var disk_tier=gold
      [[ "$(disk_field "${project}" tf-boot sizeGb)" == "20" && "$(disk_field "${project}" tf-boot labels.tier)" == "gold" ]] ||
        fail "terraform did not grow and relabel the disk"
    fi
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
  if [[ "${COMPUTE_BACKEND}" == "true" ]]; then
    grep -qx e2e-data <<<"$(gcloud compute disks list --project="${project}" --format='value(name)')" ||
      fail "the viewer cannot list disks"
    expect_denied "a viewer creating a disk" \
      gcloud compute disks create intruder --project="${project}" --zone="${ZONE}" --size=10GB
    expect_denied "a viewer resizing a disk" \
      gcloud compute disks resize e2e-data --project="${project}" --zone="${ZONE}" --size=30GB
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
  if [[ "${COMPUTE_BACKEND}" == "true" ]]; then
    remove_storage "${project}"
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
