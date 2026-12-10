#!/usr/bin/env bash
set -euo pipefail

# Build and publish a reusable GCE VM base image using gcloud (no Packer required).
# Usage:
#   ./libs/components/gcp/images/build-image.sh --project <gcp-project> --zone us-central1-a \
#     --family openbase-vm-v1 [--mise-toml path/to/base-mise.toml]

PROJECT=""
ZONE="us-central1-a"
FAMILY="openbase-vm-v1"
SOURCE_IMAGE_FAMILY="debian-12"
SOURCE_IMAGE_PROJECT="debian-cloud"
MISE_TOML_PATH=""

while [[ $# -gt 0 ]]; do
  case "$1" in
    --project) PROJECT="$2"; shift 2 ;;
    --zone) ZONE="$2"; shift 2 ;;
    --family) FAMILY="$2"; shift 2 ;;
    --mise-toml) MISE_TOML_PATH="$2"; shift 2 ;;
    *) echo "Unknown arg: $1" >&2; exit 2 ;;
  esac
done

if [[ -z "${PROJECT}" ]]; then
  echo "Usage: $0 --project <gcp-project> [--zone us-central1-a] [--family openbase-vm-v1] [--mise-toml path]" >&2
  exit 2
fi

STAMP="$(date -u +%Y%m%d-%H%M%S)"
BUILDER_VM="openbase-img-builder-${STAMP}"
IMAGE_NAME="${FAMILY}-${STAMP}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

cleanup() {
  gcloud compute instances delete "${BUILDER_VM}" \
    --project="${PROJECT}" --zone="${ZONE}" --quiet >/dev/null 2>&1 || true
}
trap cleanup EXIT

META_ARGS=("startup-script=${SCRIPT_DIR}/startup-bootstrap.sh")
if [[ -n "${MISE_TOML_PATH}" ]]; then
  META_ARGS+=("openbase-mise-toml=${MISE_TOML_PATH}")
fi

gcloud compute instances create "${BUILDER_VM}" \
  --project="${PROJECT}" \
  --zone="${ZONE}" \
  --machine-type="e2-standard-4" \
  --boot-disk-size="50GB" \
  --image-family="${SOURCE_IMAGE_FAMILY}" \
  --image-project="${SOURCE_IMAGE_PROJECT}" \
  --metadata="openbase-idle-shutdown-minutes=0" \
  --metadata-from-file="$(IFS=,; echo "${META_ARGS[*]}")"

echo "Waiting for builder VM ${BUILDER_VM} startup script to complete..."
for _ in $(seq 1 60); do
  if gcloud compute ssh "${BUILDER_VM}" --project="${PROJECT}" --zone="${ZONE}" \
    --command="test -f /etc/profile.d/openbase-instance.sh" >/dev/null 2>&1; then
    break
  fi
  sleep 10
done

gcloud compute instances stop "${BUILDER_VM}" --project="${PROJECT}" --zone="${ZONE}" --quiet

gcloud compute images create "${IMAGE_NAME}" \
  --project="${PROJECT}" \
  --source-disk="${BUILDER_VM}" \
  --source-disk-zone="${ZONE}" \
  --family="${FAMILY}"

echo "Published GCE image ${IMAGE_NAME} in family ${FAMILY} (project ${PROJECT})"
