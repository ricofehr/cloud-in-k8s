#!/usr/bin/env bash
#
# Check of the compute backend on a real cluster: the public image of the catalogue is imported
# and verified, disks are created with gcloud, blank and from the image, and pods mounting
# their volumes prove what they hold. It needs a cluster running CDI, a gateway installed with
# the compute backend enabled and the catalogue of values.yaml, and kubectl pointing at that
# cluster.
#
# Usage: run.sh <gateway-url> <admin-key-file>
#
# Environment:
#   E2E_REGION           Region of the installation to use (default: us-central1).
#   E2E_NAMESPACE        Namespace the platform runs in (default: cloud-in-k8s).
#   E2E_PROBE_IMAGE      Image of the pods that read the volumes; it must provide sh,
#                        sha256sum, head, tr and wc.
#   E2E_IMAGE_PROJECT, E2E_IMAGE, E2E_IMAGE_FAMILY, E2E_TAMPERED_IMAGE
#                        The image project, the image, its family and the image whose
#                        checksum is wrong, as values.yaml names them.

set -euo pipefail

readonly REGION="${E2E_REGION:-us-central1}"
readonly PLATFORM_NAMESPACE="${E2E_NAMESPACE:-cloud-in-k8s}"
readonly PROBE_IMAGE="${E2E_PROBE_IMAGE:-registry.k8s.io/e2e-test-images/busybox:1.37.0-1}"
readonly IMAGE_PROJECT="${E2E_IMAGE_PROJECT:-cirros-cloud}"
readonly IMAGE="${E2E_IMAGE:-cirros-063-x86-64}"
readonly IMAGE_FAMILY="${E2E_IMAGE_FAMILY:-cirros}"
readonly TAMPERED_IMAGE="${E2E_TAMPERED_IMAGE:-cirros-063-tampered}"
# CDI runs the pods that fill a volume as this user, which owns the disk image inside it.
readonly VOLUME_USER=107
readonly WAIT_SECONDS=600

err() {
  echo "storage e2e: $*" >&2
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
# Waits until a command prints the expected value.
# Globals:
#   WAIT_SECONDS
# Arguments:
#   What is waited for, the expected value, then the command.
#######################################
wait_for() {
  local what="$1" expected="$2" waited=0 got=""
  shift 2
  until got="$("$@" 2>/dev/null)" && [[ "${got}" == "${expected}" ]]; do
    ((waited += 5))
    ((waited <= WAIT_SECONDS)) || fail "${what}: still \"${got}\" after ${WAIT_SECONDS} seconds, expected \"${expected}\""
    sleep 5
  done
}

image_status() {
  gcloud compute images describe "$1" --project="${IMAGE_PROJECT}" --format='value(status)'
}

#######################################
# Prints the claim that holds the content of a disk, as its status publishes it.
# Globals:
#   NAMESPACE, ZONE
# Arguments:
#   Disk.
#######################################
volume_of() {
  local volume
  volume="$(kubectl --namespace "${NAMESPACE}" get computedisk "${ZONE}.$1" --output 'jsonpath={.status.volume}')"
  [[ -n "${volume}" ]] || fail "disk $1 publishes no volume"
  echo "${volume}"
}

#######################################
# Runs a shell command in a pod that mounts a claim read-only under /disk, and prints its
# output. The disk image of the volume is /disk/disk.img.
# Globals:
#   PROBE_IMAGE, VOLUME_USER
# Arguments:
#   Namespace, pod name, claim, shell command.
#######################################
read_volume() {
  local namespace="$1" name="$2" claim="$3" command="$4"
  kubectl apply --filename - >/dev/null <<POD
apiVersion: v1
kind: Pod
metadata:
  name: ${name}
  namespace: ${namespace}
spec:
  automountServiceAccountToken: false
  restartPolicy: Never
  terminationGracePeriodSeconds: 1
  securityContext:
    runAsNonRoot: true
    runAsUser: ${VOLUME_USER}
    runAsGroup: ${VOLUME_USER}
    fsGroup: ${VOLUME_USER}
    seccompProfile:
      type: RuntimeDefault
  containers:
    - name: reader
      image: ${PROBE_IMAGE}
      command: ["sh", "-c", $(jq --null-input --arg command "${command}" '$command')]
      securityContext:
        allowPrivilegeEscalation: false
        readOnlyRootFilesystem: true
        capabilities:
          drop: ["ALL"]
      volumeMounts:
        - name: disk
          mountPath: /disk
          readOnly: true
  volumes:
    - name: disk
      persistentVolumeClaim:
        claimName: ${claim}
        readOnly: true
POD
  if ! kubectl --namespace "${namespace}" wait pod "${name}" --for=jsonpath='{.status.phase}'=Succeeded --timeout=300s >/dev/null; then
    kubectl --namespace "${namespace}" describe pod "${name}" >&2 || true
    kubectl --namespace "${namespace}" logs "${name}" >&2 || true
    fail "the pod reading claim ${claim} did not complete"
  fi
  kubectl --namespace "${namespace}" logs "${name}"
  kubectl --namespace "${namespace}" delete pod "${name}" --wait=true >/dev/null
}

main() {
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
  export CLOUDSDK_API_ENDPOINT_OVERRIDES_IAM="${gateway_url}/iam/"
  export CLOUDSDK_API_ENDPOINT_OVERRIDES_CLOUDRESOURCEMANAGER="${gateway_url}/cloudresourcemanager/"
  export CLOUDSDK_API_ENDPOINT_OVERRIDES_COMPUTE="${gateway_url}/compute/v1/"
  gcloud auth activate-service-account --key-file="${admin_key}" --quiet

  PROJECT="storage-$(date +%s)"
  NAMESPACE="cloud-${PROJECT}"
  readonly PROJECT NAMESPACE
  step "project ${PROJECT}"
  gcloud projects create "${PROJECT}" --name="Storage check" --no-enable-cloud-apis
  ZONE="$(gcloud compute zones list --project="${PROJECT}" --filter="region:${REGION}" --format='value(name)' | head -n 1)"
  readonly ZONE
  [[ -n "${ZONE}" ]] || fail "region ${REGION} has no zone"

  step "image import: the image of the catalogue is downloaded and verified"
  [[ "$(gcloud compute images describe-from-family "${IMAGE_FAMILY}" --project="${IMAGE_PROJECT}" --format='value(name)')" == "${IMAGE}" ]] ||
    fail "family ${IMAGE_FAMILY} does not resolve to ${IMAGE}"
  wait_for "image ${IMAGE}" READY image_status "${IMAGE}"
  echo "  ready: ${IMAGE} is imported"
  local image_claim image_digest image_size
  image_claim="$(kubectl --namespace "${PLATFORM_NAMESPACE}" get datavolumes --selector cloudk8s.dev/platform-image=true \
    --output json | jq --raw-output --arg image "${IMAGE}" \
    '.items[] | select(.metadata.annotations["cloudk8s.dev/image-name"] == $image) | .metadata.name')"
  [[ -n "${image_claim}" ]] || fail "no volume of the platform namespace holds image ${IMAGE}"
  # shellcheck disable=SC2016 # The command is expanded by the shell of the pod.
  read -r image_digest image_size < <(read_volume "${PLATFORM_NAMESPACE}" read-image "${image_claim}" \
    'printf "%s %s\n" "$(sha256sum < /disk/disk.img | cut -d" " -f1)" "$(wc -c < /disk/disk.img)"')
  ((image_size > 0)) || fail "the volume of the image holds an empty disk image"
  echo "  image content: ${image_size} bytes, sha256 ${image_digest}"

  step "image import: a content that does not match its checksum is refused"
  wait_for "image ${TAMPERED_IMAGE}" FAILED image_status "${TAMPERED_IMAGE}"
  echo "  refused: ${TAMPERED_IMAGE} is FAILED"
  if gcloud compute disks create from-tampered --project="${PROJECT}" --zone="${ZONE}" \
    --image="${TAMPERED_IMAGE}" --image-project="${IMAGE_PROJECT}" >/dev/null 2>&1; then
    fail "a disk was created from an image whose content was refused"
  fi
  echo "  refused: no disk can be created from it"

  step "disk from the image: it holds the content of the image"
  gcloud compute disks create boot-1 --project="${PROJECT}" --zone="${ZONE}" \
    --image-family="${IMAGE_FAMILY}" --image-project="${IMAGE_PROJECT}"
  [[ "$(gcloud compute disks describe boot-1 --project="${PROJECT}" --zone="${ZONE}" --format='value(status)')" == "READY" ]] ||
    fail "the disk is not READY once its operation is done"
  local boot_digest
  boot_digest="$(read_volume "${NAMESPACE}" read-boot "$(volume_of boot-1)" \
    "head -c ${image_size} /disk/disk.img | sha256sum | cut -d' ' -f1")"
  [[ "${boot_digest}" == "${image_digest}" ]] ||
    fail "the disk does not hold the content of its image: sha256 ${boot_digest}, the image has ${image_digest}"
  echo "  same content: the first ${image_size} bytes of the disk are those of the image"

  step "blank disk: it is empty"
  gcloud compute disks create data-1 --project="${PROJECT}" --zone="${ZONE}" --size=1GB
  local written
  written="$(read_volume "${NAMESPACE}" read-data "$(volume_of data-1)" "tr -d '\\000' < /disk/disk.img | wc -c")"
  [[ "${written}" == "0" ]] || fail "the blank disk holds ${written} bytes that are not zero"
  echo "  empty: the blank disk holds only zeros"

  step "resize: refused on a disk type the installation does not declare expandable"
  local output
  if output="$(gcloud compute disks resize data-1 --project="${PROJECT}" --zone="${ZONE}" --size=2GB 2>&1)"; then
    fail "a disk on a storage class that cannot grow was resized"
  fi
  grep --quiet 'cannot be resized' <<<"${output}" || fail "expected the resize to be refused for its disk type, got: ${output}"
  echo "  refused: ${output##*: }"

  step "disk deletion: the volume goes with the disk"
  local data_volume
  data_volume="$(volume_of data-1)"
  gcloud compute disks delete data-1 --project="${PROJECT}" --zone="${ZONE}"
  if kubectl --namespace "${NAMESPACE}" get persistentvolumeclaim "${data_volume}" >/dev/null 2>&1; then
    fail "the claim of the deleted disk is still there once its operation is done"
  fi
  echo "  gone: claim ${data_volume}"

  step "teardown: deleting the project leaves nothing in the cluster"
  gcloud projects delete "${PROJECT}"
  wait_for "namespace ${NAMESPACE} to go" "" kubectl get namespace "${NAMESPACE}" --ignore-not-found --output name
  local left
  left="$(kubectl get datavolumes,persistentvolumeclaims --all-namespaces --selector "cloudk8s.dev/project-id=${PROJECT}" --output name)"
  [[ -z "${left}" ]] || fail "objects made for the project remain: ${left}"
  left="$(kubectl get persistentvolumes --output json |
    jq --raw-output --arg namespace "${NAMESPACE}" '.items[] | select(.spec.claimRef.namespace == $namespace) | .metadata.name')"
  [[ -z "${left}" ]] || fail "volumes of the project remain: ${left}"
  echo "  gone: the namespace, the volumes and the claims of ${PROJECT}"

  echo
  echo "storage e2e: PASSED"
}

main "$@"
