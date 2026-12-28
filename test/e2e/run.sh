#!/usr/bin/env bash
#
# End-to-end check of a cloud-in-k8s gateway with the real Google tooling: gcloud and Terraform
# create a project, service accounts, keys and IAM bindings, nested folders with projects in
# them and roles inherited from the organization and from folders, then networks, subnetworks,
# firewall rules, a router with Cloud NAT and a static external address, then disks from the
# public images, then instances on those networks and disks, with external addresses; denied
# calls are asserted, and everything is torn down. With the SQL backend, gcloud and Terraform
# also create a PostgreSQL instance with its databases and users.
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
#   E2E_SQL_BACKEND      "true" when the installation has the SQL backend, which needs the network
#                        backend for the public address of its instances. Otherwise the suite
#                        checks that Cloud SQL calls are answered as not supported.
#   E2E_SQL_BACKUPS      "true" when the installation has a backup store, which the SQL backend
#                        needs for backups: the suite then also takes, restores, clones and
#                        deletes backups of the instance it creates.
#   E2E_IMAGE_PROJECT    Image project to create disks from (default: debian-cloud).
#   E2E_IMAGE_FAMILY     Image family of that project to create disks from (default: debian-12).
#   E2E_EXPANDABLE_DISK_TYPE
#                        A disk type the installation declares expandable. When set, the suite
#                        grows a disk of that type; it always checks that a disk of type
#                        pd-standard is resized or refused as the installation declares.
#   E2E_MACHINE_TYPE     Machine type of the instances the suite creates (default: e2-micro).
#   E2E_ISSUER_KEY       Key file of the test identity provider, written by test/e2e/issuer. When
#                        set, the suite signs people in through workforce identity federation
#                        (it builds test/e2e/issuer, which needs Go). The installation must then
#                        declare the pool "people" with the provider "corp-idp" of issuer
#                        E2E_ISSUER_URI, client id "cloud-portal", that key's key set inline and
#                        the mapping google.subject=assertion.sub,google.groups=assertion.groups,
#                        and make the group "admins" of that pool a platform administrator.
#   E2E_ISSUER_URI       Issuer of that provider (default: https://idp.example.com/realms/cloud).
#   E2E_ORGANIZATION     Organization id of the installation (default: 0).
#   E2E_ORGANIZATION_DISPLAY_NAME
#                        Display name of that organization (default: its id).
#
# Instances need both backends: with both, the suite creates, changes, stops, starts and deletes
# instances; with one only, it checks that instance calls name the backend that is missing.

set -euo pipefail

readonly TF_BIN="${TF_BIN:-terraform}"
readonly NETWORK_BACKEND="${E2E_NETWORK_BACKEND:-false}"
readonly REGION="${E2E_REGION:-us-central1}"
readonly COMPUTE_BACKEND="${E2E_COMPUTE_BACKEND:-false}"
readonly SQL_BACKEND="${E2E_SQL_BACKEND:-false}"
readonly SQL_BACKUPS="${E2E_SQL_BACKUPS:-false}"
readonly IMAGE_PROJECT="${E2E_IMAGE_PROJECT:-debian-cloud}"
readonly IMAGE_FAMILY="${E2E_IMAGE_FAMILY:-debian-12}"
readonly EXPANDABLE_DISK_TYPE="${E2E_EXPANDABLE_DISK_TYPE:-}"
readonly MACHINE_TYPE="${E2E_MACHINE_TYPE:-e2-micro}"
readonly ISSUER_KEY="${E2E_ISSUER_KEY:-}"
readonly ISSUER_URI="${E2E_ISSUER_URI:-https://idp.example.com/realms/cloud}"
readonly ORGANIZATION="${E2E_ORGANIZATION:-0}"
readonly ORGANIZATION_DISPLAY_NAME="${E2E_ORGANIZATION_DISPLAY_NAME:-${ORGANIZATION}}"
readonly POOLS_PATH="iam.googleapis.com/locations/global/workforcePools"
readonly CLIENT_ID="cloud-portal"
readonly MAPPING="google.subject=assertion.sub,google.groups=assertion.groups"
INSTANCES=false
if [[ "${NETWORK_BACKEND}" == "true" && "${COMPUTE_BACKEND}" == "true" ]]; then
  INSTANCES=true
fi
readonly INSTANCES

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
# Describes a field of an instance.
# Globals:
#   ZONE
# Arguments:
#   Project, instance, gcloud format expression.
#######################################
instance_field() {
  gcloud compute instances describe "$2" --project="$1" --zone="${ZONE}" --format="value($3)"
}

#######################################
# Waits until a deleted project is gone for good.
wait_project_gone() {
  local project="$1" deadline=$((SECONDS + 180))
  while gcloud projects describe "${project}" >/dev/null 2>&1; do
    ((SECONDS < deadline)) || fail "project ${project} is still there after its deletion"
    sleep 2
  done
}

# Waits until a field of an instance reads as expected: external addresses are taken and let go
# by the controller after the operation that asked for them.
# Globals:
#   ZONE
# Arguments:
#   Project, instance, gcloud format expression, expected value (may be empty), what it means.
#######################################
wait_for_instance_field() {
  local attempt
  for attempt in $(seq 1 60); do
    if [[ "$(instance_field "$1" "$2" "$3")" == "$4" ]]; then
      return 0
    fi
    if ((attempt < 60)); then
      sleep 2
    fi
  done
  fail "$5: ${3} of ${2} reads '$(instance_field "$1" "$2" "$3")', expected '${4}'"
}

#######################################
# Describes a field of an address.
# Globals:
#   REGION
# Arguments:
#   Project, address, gcloud format expression.
#######################################
address_field() {
  gcloud compute addresses describe "$2" --project="$1" --region="${REGION}" --format="value($3)"
}

#######################################
# With one backend only, instance calls are refused and name the backend that is missing.
# Globals:
#   ZONE, COMPUTE_BACKEND
# Arguments:
#   Project.
#######################################
check_instances_unsupported() {
  local project="$1" output missing="compute"
  # Without either backend, the answer names the compute one.
  if [[ "${COMPUTE_BACKEND}" == "true" ]]; then
    missing="network"
  fi
  step "gcloud: instances are answered as not supported"
  # gcloud lists nothing, without a word, when a list is refused: an instance is asked for instead.
  if output="$(gcloud compute instances describe e2e-vm --project="${project}" --zone="${ZONE}" 2>&1)"; then
    fail "an instance was read on an installation without both backends"
  fi
  grep -q "no ${missing} backend" <<<"${output}" || fail "expected the missing ${missing} backend to be named, got: ${output}"
}

#######################################
# Instances on the subnetwork and with the disks the earlier checks created, with gcloud.
# Globals:
#   ZONE, IMAGE_PROJECT, IMAGE_FAMILY, MACHINE_TYPE, WORK_DIR
# Arguments:
#   Project, key file of its owner.
#######################################
check_instances() {
  local project="$1" owner_key="$2" address output

  step "gcloud: an instance from an image family"
  gcloud compute instances create e2e-vm --project="${project}" --zone="${ZONE}" --machine-type="${MACHINE_TYPE}" \
    --subnet=e2e-sub --image-family="${IMAGE_FAMILY}" --image-project="${IMAGE_PROJECT}" \
    --tags=web --labels=purpose=e2e --metadata=startup-script='echo e2e-startup-marker' --description="End to end"
  [[ "$(instance_field "${project}" e2e-vm status)" == "RUNNING" ]] || fail "the instance is not RUNNING"
  address="$(instance_field "${project}" e2e-vm 'networkInterfaces[0].networkIP')"
  [[ "${address}" == 10.10.0.* ]] || fail "the instance has address '${address}', outside its subnetwork"
  [[ "$(instance_field "${project}" e2e-vm 'machineType.basename()')" == "${MACHINE_TYPE}" ]] ||
    fail "the instance does not name its machine type"
  wait_for_instance_field "${project}" e2e-vm 'networkInterfaces[0].accessConfigs[0].natIP.yesno(yes=held,no=none)' held \
    "the instance got no ephemeral external address"
  grep -qx e2e-vm <<<"$(gcloud compute instances list --project="${project}" --format='value(name)')" ||
    fail "the instance is missing from the list"
  [[ "$(disk_field "${project}" e2e-vm 'users[0].basename()')" == "e2e-vm" ]] ||
    fail "the boot disk does not list its instance among its users"
  if gcloud compute disks delete e2e-vm --project="${project}" --zone="${ZONE}" >/dev/null 2>&1; then
    fail "the boot disk of an instance was deleted"
  fi

  step "gcloud: tags, metadata and labels"
  gcloud compute instances add-tags e2e-vm --project="${project}" --zone="${ZONE}" --tags=db
  gcloud compute instances remove-tags e2e-vm --project="${project}" --zone="${ZONE}" --tags=web
  [[ "$(instance_field "${project}" e2e-vm 'tags.items')" == "db" ]] || fail "the tags of the instance were not updated"
  gcloud compute instances add-metadata e2e-vm --project="${project}" --zone="${ZONE}" --metadata=team=compute
  output="$(instance_field "${project}" e2e-vm 'metadata.items')"
  if ! grep -q compute <<<"${output}" || ! grep -q e2e-startup-marker <<<"${output}"; then
    fail "the metadata of the instance was not updated, or lost a key: ${output}"
  fi
  gcloud compute instances add-labels e2e-vm --project="${project}" --zone="${ZONE}" --labels=team=compute
  [[ "$(instance_field "${project}" e2e-vm labels.team)" == "compute" && "$(instance_field "${project}" e2e-vm labels.purpose)" == "e2e" ]] ||
    fail "the labels of the instance were not updated"
  [[ "$(instance_field "${project}" e2e-vm status)" == "RUNNING" ]] || fail "changing its settings stopped the instance"

  step "gcloud: serial port output"
  gcloud compute instances get-serial-port-output e2e-vm --project="${project}" --zone="${ZONE}" >/dev/null

  step "gcloud: attach and detach a disk"
  gcloud compute instances attach-disk e2e-vm --project="${project}" --zone="${ZONE}" --disk=e2e-data --device-name=scratch
  [[ "$(instance_field "${project}" e2e-vm 'disks[1].deviceName')" == "scratch" ]] || fail "the instance does not list the attached disk"
  [[ "$(disk_field "${project}" e2e-data 'users[0].basename()')" == "e2e-vm" ]] || fail "the attached disk does not list its instance"
  [[ "$(instance_field "${project}" e2e-vm status)" == "RUNNING" ]] || fail "attaching a disk stopped the instance"
  if gcloud compute disks delete e2e-data --project="${project}" --zone="${ZONE}" >/dev/null 2>&1; then
    fail "an attached disk was deleted"
  fi
  gcloud compute instances detach-disk e2e-vm --project="${project}" --zone="${ZONE}" --disk=e2e-data
  [[ -z "$(disk_field "${project}" e2e-data users)" ]] || fail "the detached disk still lists a user"

  step "gcloud: stop, start and reset"
  gcloud compute instances stop e2e-vm --project="${project}" --zone="${ZONE}"
  [[ "$(instance_field "${project}" e2e-vm status)" == "TERMINATED" ]] || fail "the stopped instance is not TERMINATED"
  if gcloud compute instances reset e2e-vm --project="${project}" --zone="${ZONE}" >/dev/null 2>&1; then
    fail "a stopped instance was reset"
  fi
  gcloud compute instances start e2e-vm --project="${project}" --zone="${ZONE}"
  [[ "$(instance_field "${project}" e2e-vm status)" == "RUNNING" ]] || fail "the started instance is not RUNNING"
  [[ "$(instance_field "${project}" e2e-vm 'networkInterfaces[0].networkIP')" == "${address}" ]] ||
    fail "the instance changed address across a stop and a start"
  gcloud compute instances reset e2e-vm --project="${project}" --zone="${ZONE}"
  [[ "$(instance_field "${project}" e2e-vm status)" == "RUNNING" ]] || fail "the instance is not RUNNING after a reset"

  step "gcloud: external addresses"
  gcloud compute instances stop e2e-vm --project="${project}" --zone="${ZONE}"
  wait_for_instance_field "${project}" e2e-vm 'networkInterfaces[0].accessConfigs[0].natIP' "" \
    "a stopped instance kept its ephemeral address"
  gcloud compute instances start e2e-vm --project="${project}" --zone="${ZONE}"
  wait_for_instance_field "${project}" e2e-vm 'networkInterfaces[0].accessConfigs[0].natIP.yesno(yes=held,no=none)' held \
    "a started instance got no ephemeral address back"
  gcloud compute instances delete-access-config e2e-vm --project="${project}" --zone="${ZONE}" --access-config-name=external-nat
  [[ -z "$(instance_field "${project}" e2e-vm 'networkInterfaces[0].accessConfigs')" ]] ||
    fail "the access configuration outlived its deletion"
  local static
  static="$(address_field "${project}" e2e-ip address)"
  gcloud compute instances add-access-config e2e-vm --project="${project}" --zone="${ZONE}" \
    --access-config-name=external-nat --address="${static}"
  [[ "$(instance_field "${project}" e2e-vm 'networkInterfaces[0].accessConfigs[0].natIP')" == "${static}" ]] ||
    fail "the instance does not report the static address it was given"
  [[ "$(address_field "${project}" e2e-ip 'users[0].basename()')" == "e2e-vm" && "$(address_field "${project}" e2e-ip status)" == "IN_USE" ]] ||
    fail "the static address does not name the instance using it"
  if gcloud compute addresses delete e2e-ip --project="${project}" --region="${REGION}" >/dev/null 2>&1; then
    fail "an address in use was released"
  fi

  step "gcloud: refusals"
  if output="$(gcloud compute instances create e2e-twin --project="${project}" --zone="${ZONE}" --machine-type="${MACHINE_TYPE}" \
    --subnet=e2e-sub --image-family="${IMAGE_FAMILY}" --image-project="${IMAGE_PROJECT}" --private-network-ip="${address}" 2>&1)"; then
    fail "two instances were given the same address"
  fi
  if output="$(gcloud compute instances create e2e-twin --project="${project}" --zone="${ZONE}" --machine-type="${MACHINE_TYPE}" \
    --subnet=e2e-sub --image-family="${IMAGE_FAMILY}" --image-project="${IMAGE_PROJECT}" --min-cpu-platform="Intel Skylake" 2>&1)"; then
    fail "an instance asking for a minimum CPU platform was created"
  fi
  grep -q 'not supported' <<<"${output}" || fail "expected the feature to be named as not supported, got: ${output}"
  if gcloud compute disks describe e2e-twin --project="${project}" --zone="${ZONE}" >/dev/null 2>&1; then
    fail "a refused instance left its boot disk behind"
  fi

  step "gcloud: the instance role"
  local instance_admin_key="${WORK_DIR}/instance-admin.json"
  account_with_role "${project}" e2e-vmadmin roles/compute.instanceAdmin.v1 "${instance_admin_key}"
  activate "${instance_admin_key}"
  gcloud compute instances add-labels e2e-vm --project="${project}" --zone="${ZONE}" --labels=by=operator
  expect_denied "an instance administrator creating a firewall rule" \
    gcloud compute firewall-rules create e2e-intruder --project="${project}" --network=e2e-net --allow=tcp:1
  activate "${owner_key}"
}

#######################################
# Deletes what check_instances created.
# Globals:
#   ZONE
# Arguments:
#   Project.
#######################################
remove_instances() {
  local project="$1"
  step "gcloud: delete the instance"
  gcloud compute instances delete e2e-vm --project="${project}" --zone="${ZONE}"
  [[ -z "$(gcloud compute instances list --project="${project}" --format='value(name)')" ]] ||
    fail "instances remain after deletion"
  if gcloud compute disks describe e2e-vm --project="${project}" --zone="${ZONE}" >/dev/null 2>&1; then
    fail "the boot disk outlived its instance"
  fi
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

  step "gcloud: static external addresses"
  gcloud compute addresses create e2e-ip --project="${project}" --region="${REGION}" --description="End to end"
  [[ "$(address_field "${project}" e2e-ip status)" == "RESERVED" ]] || fail "the static address is not RESERVED"
  grep -q . <<<"$(address_field "${project}" e2e-ip address)" || fail "the static address holds no IP"
  gcloud compute addresses update e2e-ip --project="${project}" --region="${REGION}" --update-labels=purpose=e2e
  [[ "$(address_field "${project}" e2e-ip labels.purpose)" == "e2e" ]] || fail "the labels of the address were not updated"
  grep -qx e2e-ip <<<"$(gcloud compute addresses list --project="${project}" --format='value(name)')" ||
    fail "the static address is missing from the list"
  local output
  if output="$(gcloud compute addresses create e2e-internal --project="${project}" --region="${REGION}" --subnet=e2e-sub 2>&1)"; then
    fail "an internal address was reserved"
  fi
  grep -q 'not supported' <<<"${output}" || fail "expected internal addresses to be named as not supported, got: ${output}"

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
# Calls the Service Networking API of the gateway and, when the answer is an operation, waits for
# it and fails on its error. gcloud's services vpc-peerings commands cannot be pointed at another
# endpoint (gcloud has no Service Networking endpoint override), so the checks call the REST API
# with gcloud's access token.
# Globals:
#   GATEWAY_URL
# Arguments:
#   HTTP method, path under /servicenetworking/v1/, optional JSON body.
# Outputs:
#   The answer, or the response of the operation.
#######################################
service_networking() {
  local method="$1" path="$2" body="${3:-}" token answer attempt
  token="$(gcloud auth print-access-token)"
  local request=(curl --silent --show-error --fail-with-body -X "${method}" -H "Authorization: Bearer ${token}")
  if [[ -n "${body}" ]]; then
    request+=(-H 'Content-Type: application/json' --data "${body}")
  fi
  answer="$("${request[@]}" "${GATEWAY_URL}/servicenetworking/v1/${path}")"
  if [[ "$(jq --raw-output '.name // "" | startswith("operations/")' <<<"${answer}")" != "true" ]]; then
    echo "${answer}"
    return
  fi
  for ((attempt = 0; attempt < 60; attempt++)); do
    if [[ "$(jq --raw-output '.done // false' <<<"${answer}")" == "true" ]]; then
      if jq --exit-status '.error' <<<"${answer}" >/dev/null; then
        err "operation failed: $(jq --compact-output '.error' <<<"${answer}")"
        return 1
      fi
      jq '.response // {}' <<<"${answer}"
      return
    fi
    sleep 2
    answer="$(curl --silent --show-error --fail-with-body -H "Authorization: Bearer ${token}" \
      "${GATEWAY_URL}/servicenetworking/v1/$(jq --raw-output '.name' <<<"${answer}")")"
  done
  err "operation $(jq --raw-output '.name' <<<"${answer}") did not finish"
  return 1
}

#######################################
# Prints the reserved peering ranges of the Service Networking connection of a network, separated
# by semicolons.
# Arguments:
#   Consumer network, as projects/<number>/global/networks/<name>.
#######################################
connection_ranges() {
  service_networking GET "services/servicenetworking.googleapis.com/connections?network=$1" |
    jq --raw-output '[.connections[]?.reservedPeeringRanges | join(";")] | join(",")'
}

#######################################
# Checks private services access: ranges reserved for VPC peering with gcloud, picked or stated,
# and the Service Networking connection of a network of its own, through which the producer
# reaches them.
# Arguments:
#   Project.
#######################################
check_private_services_access() {
  local project="$1" output network connection
  step "gcloud and the Service Networking API: private services access"
  gcloud compute networks create e2e-psa-net --project="${project}" --subnet-mode=custom
  gcloud compute addresses create e2e-psa --project="${project}" --global --purpose=VPC_PEERING \
    --addresses=10.60.0.0 --prefix-length=16 --network=e2e-psa-net
  [[ "$(gcloud compute addresses describe e2e-psa --project="${project}" --global --format='value(status)')" == "RESERVED" ]] ||
    fail "the range is not RESERVED"
  gcloud compute addresses create e2e-psa-auto --project="${project}" --global --purpose=VPC_PEERING \
    --prefix-length=20 --network=e2e-psa-net
  grep -q . <<<"$(gcloud compute addresses describe e2e-psa-auto --project="${project}" --global --format='value(address)')" ||
    fail "the range stated without an address holds no block"

  network="projects/$(gcloud projects describe "${project}" --format='value(projectNumber)')/global/networks/e2e-psa-net"
  connection="$(service_networking POST services/servicenetworking.googleapis.com/connections \
    "$(jq --null-input --compact-output --arg network "${network}" '{network: $network, reservedPeeringRanges: ["e2e-psa"]}')")"
  [[ "$(jq --raw-output '.peering' <<<"${connection}")" == "servicenetworking-googleapis-com" ]] ||
    fail "the connection names no peering: ${connection}"
  [[ "$(connection_ranges "${network}")" == "e2e-psa" ]] || fail "the connection is missing from the list"
  [[ "$(gcloud compute networks describe e2e-psa-net --project="${project}" --format='value(peerings[0].name)')" == "servicenetworking-googleapis-com" ]] ||
    fail "the network does not list the peering of its connection"
  if output="$(service_networking PATCH 'services/servicenetworking.googleapis.com/connections/-?updateMask=reservedPeeringRanges' \
    "$(jq --null-input --compact-output --arg network "${network}" '{network: $network, reservedPeeringRanges: ["e2e-psa-auto"]}')" 2>&1)"; then
    fail "a range was dropped without force"
  fi
  service_networking PATCH 'services/servicenetworking.googleapis.com/connections/-?updateMask=reservedPeeringRanges&force=true' \
    "$(jq --null-input --compact-output --arg network "${network}" '{network: $network, reservedPeeringRanges: ["e2e-psa", "e2e-psa-auto"]}')" >/dev/null
  [[ "$(connection_ranges "${network}")" == "e2e-psa;e2e-psa-auto" ]] || fail "the ranges of the connection were not updated"
  if output="$(gcloud compute addresses delete e2e-psa --project="${project}" --global 2>&1)"; then
    fail "a range the connection names was deleted"
  fi
  if output="$(gcloud compute networks delete e2e-psa-net --project="${project}" 2>&1)"; then
    fail "a connected network was deleted"
  fi
  grep -q 'peering' <<<"${output}" || fail "expected the refusal to name the peering, got: ${output}"

  service_networking POST services/servicenetworking.googleapis.com/connections/servicenetworking-googleapis-com \
    "$(jq --null-input --compact-output --arg network "${network}" '{consumerNetwork: $network}')" >/dev/null
  [[ -z "$(connection_ranges "${network}")" ]] || fail "the connection remains after its deletion"
  gcloud compute addresses delete e2e-psa e2e-psa-auto --project="${project}" --global
  gcloud compute networks delete e2e-psa-net --project="${project}"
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
  step "gcloud: delete the address, the router, the firewall rules, the subnetworks and the networks"
  gcloud compute addresses delete e2e-ip --project="${project}" --region="${REGION}"
  gcloud compute routers nats delete e2e-nat --project="${project}" --region="${REGION}" --router=e2e-router
  gcloud compute routers delete e2e-router --project="${project}" --region="${REGION}"
  # Several resources per command: gcloud sends them in one batch request.
  gcloud compute firewall-rules delete e2e-allow-ssh e2e-deny-web e2e-allow-dns --project="${project}"
  gcloud compute networks subnets delete e2e-sub e2e-sub-b --project="${project}" --region="${REGION}"
  gcloud compute networks delete e2e-net e2e-auto --project="${project}"
  [[ -z "$(gcloud compute networks list --project="${project}" --format='value(name)')" ]] ||
    fail "networks remain after their deletion"
}

#######################################
# Without the SQL backend, Cloud SQL calls are refused as not supported.
# Arguments:
#   Project.
#######################################
check_sql_unsupported() {
  local project="$1" output
  step "gcloud: Cloud SQL is answered as not supported"
  if output="$(gcloud sql instances create e2e-sql --project="${project}" --region="${REGION}" \
    --database-version=POSTGRES_17 --tier=db-f1-micro 2>&1)"; then
    fail "an instance was created on an installation without the SQL backend"
  fi
  grep -q 'no SQL backend' <<<"${output}" || fail "expected the missing backend to be named, got: ${output}"
}

#######################################
# Prints a field of a Cloud SQL instance.
# Arguments:
#   Project, instance, gcloud format key.
#######################################
sql_field() {
  gcloud sql instances describe "$2" --project="$1" --format="value($3)"
}

#######################################
# Backups, restores and clones of the Cloud SQL instance e2e-sql, with gcloud.
# Globals:
#   None
# Arguments:
#   Project.
#######################################
check_sql_backups() {
  local project="$1" output backup_id cloned_at

  step "gcloud: Cloud SQL backups, restores and clones"
  gcloud sql instances patch e2e-sql --project="${project}" --backup-start-time=03:00 \
    --retained-backups-count=7 --enable-point-in-time-recovery
  [[ "$(sql_field "${project}" e2e-sql settings.backupConfiguration.enabled)" == "True" ]] ||
    fail "the backups were not turned on"
  [[ "$(sql_field "${project}" e2e-sql settings.backupConfiguration.startTime)" == "03:00" ]] ||
    fail "the backup start time was not set"

  gcloud sql backups create --instance=e2e-sql --project="${project}" --description="before the change"
  backup_id="$(gcloud sql backups list --instance=e2e-sql --project="${project}" --format='value(id)' --limit=1)"
  [[ "${backup_id}" =~ ^[0-9]+$ ]] || fail "the backup run has no numeric id, got: ${backup_id}"
  [[ "$(gcloud sql backups describe "${backup_id}" --instance=e2e-sql --project="${project}" --format='value(status)')" == "SUCCESSFUL" ]] ||
    fail "the backup run did not succeed"
  [[ "$(gcloud sql backups describe "${backup_id}" --instance=e2e-sql --project="${project}" --format='value(type)')" == "ON_DEMAND" ]] ||
    fail "the backup run is not an on-demand one"

  gcloud sql instances restore-backup e2e-sql --project="${project}" --backup-id="${backup_id}"
  [[ "$(sql_field "${project}" e2e-sql state)" == "RUNNABLE" ]] || fail "the instance is not RUNNABLE after the restore"
  if output="$(gcloud sql instances restore-backup e2e-sql --project="${project}" --backup-id=1 2>&1)"; then
    fail "a backup run that does not exist was restored"
  fi
  grep -qi 'not found\|does not exist\|notFound' <<<"${output}" || fail "expected the missing run to be named, got: ${output}"

  gcloud sql instances clone e2e-sql e2e-sql-clone --project="${project}"
  [[ "$(sql_field "${project}" e2e-sql-clone state)" == "RUNNABLE" ]] || fail "the clone is not RUNNABLE"
  cloned_at="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  gcloud sql instances clone e2e-sql e2e-sql-clone-pit --project="${project}" --point-in-time="${cloned_at}"
  [[ "$(sql_field "${project}" e2e-sql-clone-pit state)" == "RUNNABLE" ]] || fail "the clone to a point in time is not RUNNABLE"
  gcloud sql instances delete e2e-sql-clone --project="${project}"
  gcloud sql instances delete e2e-sql-clone-pit --project="${project}"

  gcloud sql backups delete "${backup_id}" --instance=e2e-sql --project="${project}"
  if grep -qx "${backup_id}" <<<"$(gcloud sql backups list --instance=e2e-sql --project="${project}" --format='value(id)')"; then
    fail "the deleted backup run is still listed"
  fi
}

#######################################
# Cloud SQL instances, databases and users, with gcloud.
# Globals:
#   REGION
# Arguments:
#   Project.
#######################################
check_sql() {
  local project="$1" output

  step "gcloud: create a Cloud SQL instance"
  gcloud sql instances create e2e-sql --project="${project}" --region="${REGION}" \
    --database-version=POSTGRES_17 --tier=db-f1-micro
  [[ "$(sql_field "${project}" e2e-sql state)" == "RUNNABLE" ]] || fail "the instance is not RUNNABLE"
  [[ "$(sql_field "${project}" e2e-sql databaseVersion)" == "POSTGRES_17" ]] || fail "the instance runs another version"
  [[ "$(sql_field "${project}" e2e-sql 'ipAddresses[0].type')" == "PRIMARY" ]] || fail "the instance has no public address"
  grep -qx e2e-sql <<<"$(gcloud sql instances list --project="${project}" --format='value(name)')" ||
    fail "the instance is missing from the list"
  if output="$(gcloud sql instances create e2e-sql --project="${project}" --region="${REGION}" \
    --database-version=POSTGRES_17 --tier=db-f1-micro 2>&1)"; then
    fail "an instance was created under a name that is taken"
  fi
  grep -q 'already exists' <<<"${output}" || fail "expected the refusal to say the name is taken, got: ${output}"

  step "gcloud: patch the settings, restart"
  gcloud sql instances patch e2e-sql --project="${project}" --database-flags=max_connections=100 \
    --tier=db-g1-small --deletion-protection
  [[ "$(sql_field "${project}" e2e-sql settings.tier)" == "db-g1-small" ]] || fail "the tier was not patched"
  [[ "$(sql_field "${project}" e2e-sql 'settings.databaseFlags[0].value')" == "100" ]] || fail "the flag was not patched"
  [[ "$(sql_field "${project}" e2e-sql settings.settingsVersion)" == "2" ]] || fail "the settings version did not advance"
  gcloud sql instances restart e2e-sql --project="${project}"

  step "gcloud: grow the disk, change the availability and stop and start the instance"
  gcloud sql instances patch e2e-sql --project="${project}" --storage-size=20GB
  [[ "$(sql_field "${project}" e2e-sql settings.dataDiskSizeGb)" == "20" ]] || fail "the disk was not grown"
  if gcloud sql instances patch e2e-sql --project="${project}" --storage-size=10GB >/dev/null 2>&1; then
    fail "the disk was shrunk"
  fi
  [[ "$(sql_field "${project}" e2e-sql settings.dataDiskSizeGb)" == "20" ]] || fail "a refused shrink changed the disk"
  gcloud sql instances patch e2e-sql --project="${project}" --availability-type=REGIONAL
  [[ "$(sql_field "${project}" e2e-sql settings.availabilityType)" == "REGIONAL" ]] || fail "the instance is not regional"
  [[ -n "$(sql_field "${project}" e2e-sql secondaryGceZone)" ]] || fail "a regional instance reports no secondary zone"
  gcloud sql instances patch e2e-sql --project="${project}" --availability-type=ZONAL
  [[ -z "$(sql_field "${project}" e2e-sql secondaryGceZone)" ]] || fail "a zonal instance reports a secondary zone"
  gcloud sql instances patch e2e-sql --project="${project}" --activation-policy=NEVER
  [[ "$(sql_field "${project}" e2e-sql settings.activationPolicy)" == "NEVER" ]] || fail "the instance was not stopped"
  gcloud sql instances patch e2e-sql --project="${project}" --activation-policy=ALWAYS
  [[ "$(sql_field "${project}" e2e-sql settings.activationPolicy)" == "ALWAYS" ]] || fail "the instance was not started"
  [[ "$(sql_field "${project}" e2e-sql state)" == "RUNNABLE" ]] || fail "the instance is not RUNNABLE after the changes"
  if output="$(gcloud sql instances patch e2e-sql --project="${project}" --database-flags=shared_preload_libraries=x 2>&1)"; then
    fail "a flag that is not offered was set"
  fi
  grep -q 'shared_preload_libraries' <<<"${output}" || fail "expected the refusal to name the flag, got: ${output}"

  if output="$(gcloud sql instances delete e2e-sql --project="${project}" 2>&1)"; then
    fail "an instance with deletion protection was deleted"
  fi
  grep -q 'deletion protection' <<<"${output}" || fail "expected the refusal to name deletion protection, got: ${output}"
  gcloud sql instances patch e2e-sql --project="${project}" --no-deletion-protection

  step "gcloud: databases and users"
  gcloud sql databases create e2e-db --instance=e2e-sql --project="${project}"
  grep -qx e2e-db <<<"$(gcloud sql databases list --instance=e2e-sql --project="${project}" --format='value(name)')" ||
    fail "the database is missing from the list"
  grep -qx postgres <<<"$(gcloud sql databases list --instance=e2e-sql --project="${project}" --format='value(name)')" ||
    fail "the postgres database is missing from the list"
  gcloud sql users create e2e-user --instance=e2e-sql --project="${project}" --password=e2e-passw0rd
  gcloud sql users set-password e2e-user --instance=e2e-sql --project="${project}" --password=an0ther-passw0rd
  grep -qx e2e-user <<<"$(gcloud sql users list --instance=e2e-sql --project="${project}" --format='value(name)')" ||
    fail "the user is missing from the list"
  if gcloud sql users create postgres --instance=e2e-sql --project="${project}" --password=x >/dev/null 2>&1; then
    fail "the postgres user was created"
  fi
  gcloud sql users delete e2e-user --instance=e2e-sql --project="${project}"
  gcloud sql databases delete e2e-db --instance=e2e-sql --project="${project}"

  if [[ "${SQL_BACKUPS}" == "true" ]]; then
    check_sql_backups "${project}"
  fi

  step "gcloud: tiers and flags"
  grep -qx db-f1-micro <<<"$(gcloud sql tiers list --project="${project}" --format='value(tier)')" ||
    fail "the tier is missing from the list"
  grep -qx max_connections <<<"$(gcloud sql flags list --database-version=POSTGRES_17 --format='value(name)')" ||
    fail "the flag is missing from the list"

  step "gcloud: delete the Cloud SQL instance"
  gcloud sql instances delete e2e-sql --project="${project}"
  [[ -z "$(gcloud sql instances list --project="${project}" --format='value(name)')" ]] ||
    fail "instances remain after deletion"
}

#######################################
# Signs a person in with gcloud through a workforce credential configuration: the test issuer
# mints their ID token into the file the configuration reads, and the configuration's token and
# introspection addresses are rewritten to the platform's.
# Globals:
#   WORK_DIR, ISSUER_KEY, ISSUER_URI, CLIENT_ID
# Arguments:
#   Gateway URL, pool, subject, comma-separated groups (may be empty).
#######################################
federated_login() {
  local gateway_url="$1" pool="$2" subject="$3" groups="$4"
  local id_token="${WORK_DIR}/${pool}-${subject}.jwt" config="${WORK_DIR}/${pool}-${subject}.json"
  "${WORK_DIR}/issuer" token -key="${ISSUER_KEY}" -issuer="${ISSUER_URI}" -audience="${CLIENT_ID}" \
    -subject="${subject}" -groups="${groups}" >"${id_token}"
  gcloud iam workforce-pools create-cred-config "locations/global/workforcePools/${pool}/providers/corp-idp" \
    --subject-token-type=urn:ietf:params:oauth:token-type:id_token --credential-source-file="${id_token}" \
    --workforce-pool-user-project=e2e-billing --output-file="${config}.google"
  jq --arg token_url "${gateway_url}/sts/v1/token" --arg token_info_url "${gateway_url}/sts/v1/introspect" \
    '.token_url = $token_url | .token_info_url = $token_info_url' "${config}.google" >"${config}"
  gcloud auth login --cred-file="${config}" --quiet
}

#######################################
# Workforce identity federation with gcloud: pools and providers, a declared administrator
# creating a project, a group of another pool bound in it and used, a disabled provider.
# Globals:
#   WORK_DIR, ORGANIZATION, ISSUER_KEY, ISSUER_URI, POOLS_PATH, CLIENT_ID, MAPPING
# Arguments:
#   Gateway URL, administrator key file.
#######################################
check_workforce_federation() {
  local gateway_url="$1" admin_key="$2" script_dir output
  script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
  (cd "${script_dir}" && go build -o "${WORK_DIR}/issuer" ./issuer)
  local project
  project="e2e-fed-$(date +%s)"
  activate "${admin_key}"

  step "gcloud: the declared workforce pool is read-only"
  [[ "$(gcloud iam workforce-pools describe people --location=global --format='value(state)')" == "ACTIVE" ]] ||
    fail "the declared pool people is not ACTIVE"
  [[ "$(gcloud iam workforce-pools describe people --location=global --format='value(parent)')" == "organizations/${ORGANIZATION}" ]] ||
    fail "the declared pool does not belong to organizations/${ORGANIZATION}"
  if output="$(gcloud iam workforce-pools delete people --location=global 2>&1)"; then
    fail "a declared pool was deleted through the API"
  fi
  grep -q 'FAILED_PRECONDITION\|declared by the installation' <<<"${output}" ||
    fail "expected the declared pool to be refused as such, got: ${output}"

  step "gcloud: create, describe, list and update a workforce pool"
  gcloud iam workforce-pools create partners --location=global --organization="${ORGANIZATION}" \
    --display-name="Partners" --session-duration=3600s
  [[ "$(gcloud iam workforce-pools describe partners --location=global --format='value(name,parent,state)')" == \
    "locations/global/workforcePools/partners"$'\t'"organizations/${ORGANIZATION}"$'\t'"ACTIVE" ]] ||
    fail "the pool does not show its name, its parent and state ACTIVE"
  grep -qx 'locations/global/workforcePools/partners' <<<"$(gcloud iam workforce-pools list --location=global \
    --organization="${ORGANIZATION}" --format='value(name)')" || fail "the pool is missing from the list"
  gcloud iam workforce-pools update partners --location=global --description="Partners of the suite"
  [[ "$(gcloud iam workforce-pools describe partners --location=global --format='value(description)')" == "Partners of the suite" ]] ||
    fail "the pool was not updated"

  step "gcloud: create, describe and list an OpenID Connect provider"
  "${WORK_DIR}/issuer" jwks "${ISSUER_KEY}" >"${WORK_DIR}/jwks.json"
  gcloud iam workforce-pools providers create-oidc corp-idp --workforce-pool=partners --location=global \
    --issuer-uri="${ISSUER_URI}" --client-id="${CLIENT_ID}" --attribute-mapping="${MAPPING}" \
    --jwk-json-path="${WORK_DIR}/jwks.json" \
    --web-sso-response-type=id-token --web-sso-assertion-claims-behavior=only-id-token-claims
  [[ "$(gcloud iam workforce-pools providers describe corp-idp --workforce-pool=partners --location=global --format=json |
    jq -r '[.oidc.issuerUri, .oidc.clientId, .attributeMapping["google.subject"]] | join(" ")')" == \
    "${ISSUER_URI} ${CLIENT_ID} assertion.sub" ]] || fail "the provider does not show its issuer, client id and mapping"
  grep -q '/providers/corp-idp$' <<<"$(gcloud iam workforce-pools providers list --workforce-pool=partners \
    --location=global --format='value(name)')" || fail "the provider is missing from the list"

  step "gcloud: a person of the declared administrator group creates a project"
  federated_login "${gateway_url}" people alice admins
  [[ "$(gcloud config get-value account 2>/dev/null)" == "principal://${POOLS_PATH}/people/subject/alice" ]] ||
    fail "gcloud is not signed in as the federated person"
  gcloud projects create "${project}" --name="Federated" --no-enable-cloud-apis
  grep -qx "${project}" <<<"$(gcloud projects list --format='value(projectId)')" ||
    fail "the federated creator does not list the project"

  step "gcloud: a federated member is bound on the organization through the API"
  activate "${admin_key}"
  gcloud organizations add-iam-policy-binding "${ORGANIZATION}" --member="principal://${POOLS_PATH}/people/subject/dave" \
    --role=roles/resourcemanager.organizationViewer --condition=None >/dev/null
  federated_login "${gateway_url}" people dave ""
  gcloud organizations describe "${ORGANIZATION}" >/dev/null ||
    fail "a person bound on the organization cannot read it"

  step "gcloud: a group of another pool is bound in the project and used"
  gcloud config set account "principal://${POOLS_PATH}/people/subject/alice"
  gcloud projects add-iam-policy-binding "${project}" --member="principalSet://${POOLS_PATH}/partners/group/dev" \
    --role=roles/viewer --condition=None >/dev/null
  federated_login "${gateway_url}" partners bob dev
  grep -qx "${project}" <<<"$(gcloud projects list --format='value(projectId)')" ||
    fail "a member of the bound group does not list the project"
  gcloud iam service-accounts list --project="${project}" >/dev/null ||
    fail "a member of the bound group cannot list the service accounts of the project"
  expect_denied "a member of a group bound to roles/viewer creating a service account" \
    gcloud iam service-accounts create intruder --project="${project}"
  federated_login "${gateway_url}" partners carol ""
  expect_denied "a person of the pool outside the group" gcloud projects describe "${project}"

  step "gcloud: a disabled provider refuses its tokens"
  activate "${admin_key}"
  gcloud iam workforce-pools providers update-oidc corp-idp --workforce-pool=partners --location=global --disabled
  gcloud config set account "principal://${POOLS_PATH}/partners/subject/bob"
  if output="$(gcloud projects describe "${project}" 2>&1)"; then
    fail "a token obtained through a disabled provider still works"
  fi
  grep -q 'UNAUTHENTICATED' <<<"${output}" || fail "expected the token to be refused as unauthenticated, got: ${output}"
  if output="$(federated_login "${gateway_url}" partners bob dev 2>&1)"; then
    fail "a disabled provider still exchanges ID tokens"
  fi
  grep -q 'invalid_grant' <<<"${output}" || fail "expected the exchange to be refused with invalid_grant, got: ${output}"

  step "gcloud: delete the provider and the pool"
  activate "${admin_key}"
  gcloud iam workforce-pools providers delete corp-idp --workforce-pool=partners --location=global
  gcloud iam workforce-pools delete partners --location=global
  if output="$(gcloud iam workforce-pools describe partners --location=global 2>&1)"; then
    fail "a deleted pool is still found"
  fi
  grep -qi 'not.found' <<<"${output}" || fail "expected the deleted pool to be answered as not found, got: ${output}"
  gcloud projects delete "${project}"
}

#######################################
# Prints the id of the folder of a display name directly under a parent.
# Arguments:
#   gcloud parent flag (--organization=<id> or --folder=<id>), display name.
#######################################
folder_id() {
  local parent_flag="$1" name="$2"
  gcloud resource-manager folders list "${parent_flag}" --format='value(name,displayName)' |
    awk -F'\t' -v name="${name}" '$2 == name { sub("folders/", "", $1); print $1 }'
}

#######################################
# Moves a project to a folder as gcloud beta projects move does, reading the project and writing
# it back with its new parent: the move command is not in gcloud's GA track.
# Arguments:
#   Gateway URL, project, folder id.
#######################################
move_project() {
  local gateway_url="$1" project="$2" folder="$3" token body
  token="$(gcloud auth print-access-token)"
  body="$(curl --silent --show-error --fail -H "Authorization: Bearer ${token}" \
    "${gateway_url}/cloudresourcemanager/v1/projects/${project}" |
    jq --arg folder "${folder}" '.parent = {type: "folder", id: $folder}')"
  curl --silent --show-error --fail -X PUT -H "Authorization: Bearer ${token}" -H 'Content-Type: application/json' \
    --data "${body}" "${gateway_url}/cloudresourcemanager/v1/projects/${project}" >/dev/null
}

#######################################
# The resource hierarchy with gcloud: the organization, nested folders, projects created in and
# moved between folders, and roles inherited from the organization and from folders.
# Globals:
#   WORK_DIR, ORGANIZATION, ORGANIZATION_DISPLAY_NAME
# Arguments:
#   Gateway URL, administrator key file.
#######################################
check_hierarchy() {
  local gateway_url="$1" admin_key="$2" suffix output
  suffix="$(date +%s)"
  local nested="e2e-nested-${suffix}" sibling="e2e-sibling-${suffix}"
  local reader="e2e-reader@${sibling}.iam.gserviceaccount.com" reader_key="${WORK_DIR}/reader.json"
  activate "${admin_key}"

  step "gcloud: list and describe the organization"
  # gcloud prints the name of an organization as its id.
  output="$(gcloud organizations list --format='value(name)' 2>&1)"
  grep -qxE "(organizations/)?${ORGANIZATION}" <<<"${output}" ||
    fail "the organization is missing from the list: ${output}"
  [[ "$(gcloud organizations describe "${ORGANIZATION}" --format='value(displayName)')" == "${ORGANIZATION_DISPLAY_NAME}" ]] ||
    fail "the organization does not show its display name ${ORGANIZATION_DISPLAY_NAME}"

  step "gcloud: create, list, describe and rename nested folders"
  gcloud resource-manager folders create --display-name="e2e-eng-${suffix}" --organization="${ORGANIZATION}" >/dev/null
  gcloud resource-manager folders create --display-name="e2e-ops-${suffix}" --organization="${ORGANIZATION}" >/dev/null
  local eng ops team
  eng="$(folder_id --organization="${ORGANIZATION}" "e2e-eng-${suffix}")"
  ops="$(folder_id --organization="${ORGANIZATION}" "e2e-ops-${suffix}")"
  [[ -n "${eng}" && -n "${ops}" ]] || fail "the folders are missing from the list of the organization"
  gcloud resource-manager folders create --display-name="e2e-team-${suffix}" --folder="${eng}" >/dev/null
  team="$(folder_id --folder="${eng}" "e2e-team-${suffix}")"
  [[ "$(gcloud resource-manager folders describe "${team}" --format='value(parent,lifecycleState)')" == \
    "folders/${eng}"$'\t'"ACTIVE" ]] || fail "the nested folder does not show its parent and state ACTIVE"
  gcloud resource-manager folders update "${team}" --display-name="e2e-core-${suffix}" >/dev/null
  [[ "$(gcloud resource-manager folders describe "${team}" --format='value(displayName)')" == "e2e-core-${suffix}" ]] ||
    fail "the folder was not renamed"

  step "gcloud: create projects in folders and read their ancestry"
  gcloud projects create "${nested}" --folder="${team}" --no-enable-cloud-apis
  gcloud projects create "${sibling}" --folder="${ops}" --no-enable-cloud-apis
  [[ "$(gcloud projects describe "${nested}" --format='value(parent.type,parent.id)')" == "folder"$'\t'"${team}" ]] ||
    fail "the project does not show its folder as parent"
  [[ "$(gcloud projects get-ancestors "${nested}" --format='value(id)' | paste -sd ' ' -)" == \
    "${nested} ${team} ${eng} ${ORGANIZATION}" ]] || fail "the ancestry of the project is not project, folders, organization"
  if output="$(gcloud resource-manager folders delete "${team}" 2>&1)"; then
    fail "a folder holding a project was deleted"
  fi
  grep -q 'FAILED_PRECONDITION\|not empty\|holds' <<<"${output}" ||
    fail "expected a folder holding a project to be refused, got: ${output}"

  step "gcloud: a role bound on a folder holds in the projects below it, not beside it"
  gcloud iam service-accounts create e2e-reader --project="${sibling}"
  gcloud iam service-accounts keys create "${reader_key}" --iam-account="${reader}"
  gcloud resource-manager folders add-iam-policy-binding "${eng}" --member="serviceAccount:${reader}" \
    --role=roles/viewer --condition=None >/dev/null
  activate "${reader_key}"
  gcloud projects describe "${nested}" >/dev/null || fail "a viewer of a folder cannot read a project two levels below it"
  expect_denied "a viewer of a folder reading a project of a sibling folder" gcloud projects describe "${sibling}"
  expect_denied "a viewer of a folder reading the organization" gcloud organizations describe "${ORGANIZATION}"

  step "gcloud: a role bound on the organization holds everywhere"
  activate "${admin_key}"
  gcloud organizations add-iam-policy-binding "${ORGANIZATION}" --member="serviceAccount:${reader}" \
    --role=roles/resourcemanager.organizationViewer --condition=None >/dev/null
  activate "${reader_key}"
  gcloud organizations describe "${ORGANIZATION}" >/dev/null || fail "an organization viewer cannot read the organization"
  activate "${admin_key}"
  gcloud organizations remove-iam-policy-binding "${ORGANIZATION}" --member="serviceAccount:${reader}" \
    --role=roles/resourcemanager.organizationViewer >/dev/null

  step "gcloud: a project and a folder moved lose what they inherited"
  move_project "${gateway_url}" "${nested}" "${ops}"
  [[ "$(gcloud projects describe "${nested}" --format='value(parent.id)')" == "${ops}" ]] || fail "the project was not moved"
  activate "${reader_key}"
  expect_denied "a viewer of a folder reading a project moved out of it" gcloud projects describe "${nested}"
  activate "${admin_key}"
  gcloud resource-manager folders move "${team}" --organization="${ORGANIZATION}" >/dev/null
  [[ "$(gcloud resource-manager folders describe "${team}" --format='value(parent)')" == "organizations/${ORGANIZATION}" ]] ||
    fail "the folder was not moved"
  if output="$(gcloud resource-manager folders move "${eng}" --folder="${eng}" 2>&1)"; then
    fail "a folder was moved under itself"
  fi
  grep -q 'FAILED_PRECONDITION\|cycle\|under itself' <<<"${output}" ||
    fail "expected a move under itself to be refused, got: ${output}"

  step "gcloud: delete the projects and the folders"
  gcloud projects delete "${nested}"
  gcloud projects delete "${sibling}"
  # A project being deleted still holds its folder until the controller has removed it.
  wait_project_gone "${nested}"
  wait_project_gone "${sibling}"
  local folder
  for folder in "${team}" "${eng}" "${ops}"; do
    gcloud resource-manager folders delete "${folder}" >/dev/null
  done
  if gcloud resource-manager folders describe "${eng}" >/dev/null 2>&1; then
    fail "a deleted folder is still found"
  fi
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
  # gcloud appends sql/v1beta4/ to the override of the SQL API, unlike the others, which end the paths.
  export CLOUDSDK_API_ENDPOINT_OVERRIDES_SQL="${gateway_url}/"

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
    check_private_services_access "${project}"
  else
    check_networking_unsupported "${project}"
  fi
  if [[ "${COMPUTE_BACKEND}" == "true" ]]; then
    check_storage "${project}"
  else
    check_storage_unsupported "${project}"
  fi
  if [[ "${INSTANCES}" == "true" ]]; then
    check_instances "${project}" "${owner_key}"
  else
    check_instances_unsupported "${project}"
  fi
  if [[ "${SQL_BACKEND}" == "true" ]]; then
    check_sql "${project}"
  else
    check_sql_unsupported "${project}"
  fi

  step "terraform: create a viewer account, its key and its bindings as the owner"
  export TF_VAR_gateway_url="${gateway_url}"
  export TF_VAR_credentials_file="${owner_key}"
  export TF_VAR_admin_credentials_file="${admin_key}"
  export TF_VAR_organization="${ORGANIZATION}"
  export TF_VAR_project="${project}"
  export TF_VAR_region="${REGION}"
  export TF_VAR_network_backend="${NETWORK_BACKEND}"
  export TF_VAR_compute_backend="${COMPUTE_BACKEND}"
  export TF_VAR_sql_backend="${SQL_BACKEND}"
  export TF_VAR_sql_backups="${SQL_BACKUPS}"
  export TF_VAR_zone="${ZONE}"
  export TF_VAR_image_project="${IMAGE_PROJECT}"
  export TF_VAR_image_family="${IMAGE_FAMILY}"
  export TF_VAR_disk_type="${EXPANDABLE_DISK_TYPE:-pd-standard}"
  export TF_VAR_machine_type="${MACHINE_TYPE}"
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
    step "terraform: change the ranges of the Service Networking connection"
    tf apply -input=false -auto-approve -no-color -var 'psa_ranges=["tf-psa","tf-psa-extra"]'
    expect_empty_plan "the ranges of the connection were changed" -var 'psa_ranges=["tf-psa","tf-psa-extra"]'
    [[ "$(connection_ranges "projects/$(gcloud projects describe "${project}" --format='value(projectNumber)')/global/networks/tf-net")" == "tf-psa;tf-psa-extra" ]] ||
      fail "terraform did not change the ranges of the connection"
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
  if [[ "${INSTANCES}" == "true" ]]; then
    [[ "$(instance_field "${project}" tf-vm status)" == "RUNNING" ]] || fail "terraform's instance is not RUNNING"
    [[ "$(instance_field "${project}" tf-vm 'disks[1].deviceName')" == "data" ]] || fail "terraform's instance lacks its attached disk"
    [[ "$(instance_field "${project}" tf-vm 'networkInterfaces[0].accessConfigs[0].natIP')" == "$(address_field "${project}" tf-address address)" ]] ||
      fail "terraform's instance does not hold terraform's static address"
    step "terraform: change the tags, the labels and the metadata of an instance in place"
    tf apply -input=false -auto-approve -no-color -var instance_tag=db
    expect_empty_plan "the instance was changed" -var instance_tag=db
    [[ "$(instance_field "${project}" tf-vm 'tags.items')" == "db" && "$(instance_field "${project}" tf-vm labels.tag)" == "db" ]] ||
      fail "terraform did not change the tags and the labels of the instance"
    grep -q 'tf-started-db' <<<"$(instance_field "${project}" tf-vm 'metadata.items')" ||
      fail "terraform did not change the metadata of the instance"
  fi
  if [[ "${SQL_BACKEND}" == "true" ]]; then
    [[ "$(sql_field "${project}" tf-sql state)" == "RUNNABLE" ]] || fail "terraform's Cloud SQL instance is not RUNNABLE"
    grep -qx tf-db <<<"$(gcloud sql databases list --instance=tf-sql --project="${project}" --format='value(name)')" ||
      fail "terraform's database is missing"
    grep -qx tf-user <<<"$(gcloud sql users list --instance=tf-sql --project="${project}" --format='value(name)')" ||
      fail "terraform's user is missing"
    step "terraform: change the tier of a Cloud SQL instance in place"
    tf apply -input=false -auto-approve -no-color -var sql_tier=db-g1-small
    expect_empty_plan "the Cloud SQL instance was changed" -var sql_tier=db-g1-small
    [[ "$(sql_field "${project}" tf-sql settings.tier)" == "db-g1-small" ]] || fail "terraform did not change the tier"
    step "terraform: grow the disk, change the availability, the flags and the activation policy in place"
    local sql_vars=(-var sql_tier=db-g1-small -var sql_disk_size=20 -var sql_availability_type=REGIONAL
      -var sql_activation_policy=NEVER -var sql_max_connections=150)
    tf apply -input=false -auto-approve -no-color "${sql_vars[@]}"
    expect_empty_plan "the Cloud SQL instance was changed again" "${sql_vars[@]}"
    [[ "$(sql_field "${project}" tf-sql settings.dataDiskSizeGb)" == "20" ]] || fail "terraform did not grow the disk"
    [[ "$(sql_field "${project}" tf-sql settings.availabilityType)" == "REGIONAL" ]] || fail "terraform did not make the instance regional"
    [[ "$(sql_field "${project}" tf-sql settings.activationPolicy)" == "NEVER" ]] || fail "terraform did not stop the instance"
    [[ "$(sql_field "${project}" tf-sql 'settings.databaseFlags[0].value')" == "150" ]] || fail "terraform did not set the flag"
    if [[ "${SQL_BACKUPS}" == "true" ]]; then
      step "terraform: back up a Cloud SQL instance"
      sql_vars+=(-var sql_backups=true)
      tf apply -input=false -auto-approve -no-color "${sql_vars[@]}"
      expect_empty_plan "the backup configuration of the Cloud SQL instance was changed again" "${sql_vars[@]}"
      [[ "$(sql_field "${project}" tf-sql settings.backupConfiguration.enabled)" == "True" ]] || fail "terraform did not turn the backups on"
      [[ "$(sql_field "${project}" tf-sql settings.backupConfiguration.startTime)" == "03:00" ]] || fail "terraform did not set the backup start time"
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
  local child_folder
  child_folder="$(tf output -raw child_folder)"
  [[ "$(gcloud resource-manager folders describe "${child_folder#folders/}" --format='value(displayName)')" == "tf-child" ]] ||
    fail "the viewer bound on terraform's folder cannot read it"
  gcloud organizations describe "${ORGANIZATION}" >/dev/null ||
    fail "the viewer bound on the organization by terraform cannot read it"
  if [[ "${NETWORK_BACKEND}" == "true" ]]; then
    grep -qx e2e-net <<<"$(gcloud compute networks list --project="${project}" --format='value(name)')" ||
      fail "the viewer cannot list networks"
    expect_denied "a viewer creating a network" \
      gcloud compute networks create intruder --project="${project}" --subnet-mode=custom
    grep -qx e2e-ip <<<"$(gcloud compute addresses list --project="${project}" --format='value(name)')" ||
      fail "the viewer cannot list addresses"
    expect_denied "a viewer reserving an address" \
      gcloud compute addresses create intruder --project="${project}" --region="${REGION}"
  fi
  if [[ "${COMPUTE_BACKEND}" == "true" ]]; then
    grep -qx e2e-data <<<"$(gcloud compute disks list --project="${project}" --format='value(name)')" ||
      fail "the viewer cannot list disks"
    expect_denied "a viewer creating a disk" \
      gcloud compute disks create intruder --project="${project}" --zone="${ZONE}" --size=10GB
    expect_denied "a viewer resizing a disk" \
      gcloud compute disks resize e2e-data --project="${project}" --zone="${ZONE}" --size=30GB
  fi
  if [[ "${INSTANCES}" == "true" ]]; then
    grep -qx e2e-vm <<<"$(gcloud compute instances list --project="${project}" --zones="${ZONE}" --format='value(name)')" ||
      fail "the viewer cannot list instances"
    gcloud compute instances get-serial-port-output e2e-vm --project="${project}" --zone="${ZONE}" >/dev/null ||
      fail "the viewer cannot read the serial port of an instance"
    expect_denied "a viewer stopping an instance" \
      gcloud compute instances stop e2e-vm --project="${project}" --zone="${ZONE}"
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
  if [[ "${INSTANCES}" == "true" ]]; then
    remove_instances "${project}"
  fi
  if [[ "${NETWORK_BACKEND}" == "true" ]]; then
    remove_networking "${project}"
  fi
  if [[ "${COMPUTE_BACKEND}" == "true" ]]; then
    remove_storage "${project}"
  fi

  step "gcloud: delete the project"
  activate "${admin_key}"
  gcloud projects delete "${project}"

  check_hierarchy "${gateway_url}" "${admin_key}"

  if [[ -n "${ISSUER_KEY}" ]]; then
    check_workforce_federation "${gateway_url}" "${admin_key}"
  else
    echo "E2E_ISSUER_KEY is not set, skipping workforce identity federation"
  fi

  step "gateway: no unmatched route"
  check_unmatched_routes

  echo
  echo "e2e: PASSED"
}

main "$@"
