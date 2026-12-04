#!/usr/bin/env bash
#
# End-to-end check of a gcp-in-k8s gateway with the real Google tooling: gcloud and Terraform
# create a project, service accounts, keys and IAM bindings, a denied call is asserted, and
# everything is torn down.
#
# Usage: run.sh <gateway-url> <admin-key-file>
#
# Environment:
#   TF_BIN           Terraform-compatible binary (default: terraform).
#   GATEWAY_LOG_CMD  Command printing the gateway logs. When set, the run fails if the gateway
#                    logged a call it does not implement.

set -euo pipefail

readonly TF_BIN="${TF_BIN:-terraform}"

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

  step "terraform: create a viewer account, its key and its bindings as the owner"
  export TF_VAR_gateway_url="${gateway_url}"
  export TF_VAR_credentials_file="${owner_key}"
  export TF_VAR_project="${project}"
  export TF_IN_AUTOMATION=1
  tf init -input=false -no-color >/dev/null
  tf apply -input=false -auto-approve -no-color
  tf plan -input=false -no-color -detailed-exitcode >/dev/null ||
    fail "terraform plan is not empty after apply"
  tf output -raw viewer_key | base64 --decode >"${viewer_key}"
  local viewer
  viewer="$(tf output -raw viewer_email)"

  step "gcloud: the viewer can read and cannot write"
  activate "${viewer_key}"
  grep -qx "${viewer}" <<<"$(gcloud iam service-accounts list --project="${project}" --format='value(email)')" ||
    fail "the viewer cannot list service accounts"
  local denied
  if denied="$(gcloud iam service-accounts create intruder --project="${project}" 2>&1)"; then
    fail "a viewer created a service account"
  fi
  # gcloud turns a 403 PERMISSION_DENIED into its own sentence.
  grep -qE 'PERMISSION_DENIED|does not have permission' <<<"${denied}" ||
    fail "expected a permission error, got: ${denied}"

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

  step "gcloud: delete the project"
  activate "${admin_key}"
  gcloud projects delete "${project}"

  step "gateway: no unmatched route"
  check_unmatched_routes

  echo
  echo "e2e: PASSED"
}

main "$@"
