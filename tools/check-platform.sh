#!/usr/bin/env bash
# Compares the images of the platform charts and manifests with deploy/platform/images.txt and log-filter/Dockerfile.
# After an update of a chart, an old program would otherwise stay in the own image, or a new program would have no log filter.
set -euo pipefail
shopt -s inherit_errexit

root=$(cd "$(dirname "$0")/.." && pwd)
platform="${root}/deploy/platform"
charts="${root}/.cache/charts"
mkdir -p "${charts}"

failed=0
fail() { echo "$1" >&2; failed=1; }

# chart_of <release>: downloads the chart if it is not there, compares its checksum, and prints its path.
chart_of() {
  local row chart version checksum file
  row=$(grep -E "^$1 " "${platform}/charts.txt")
  read -r _ _ chart version checksum <<<"${row}"
  file="${charts}/$(basename "${chart}")-${version}.tgz"
  if [[ ! -f "${file}" ]]; then helm pull "${chart}" --version "${version}" --destination "${charts}" >/dev/null 2>&1; fi
  echo "${checksum}  ${file}" | sha256sum -c >/dev/null
  echo "${file}"
}

# rows <release>: name of the image, and value of the chart.
rows() { awk -v release="$1" '$1 != "#" && $2 == release { print $1, $3 }' "${platform}/images.txt"; }

# stage_of <name>: the image and its digest from which log-filter/Dockerfile makes this own image.
stage_of() {
  local stage
  stage=$(sed -nE "s/^FROM ([^@ ]+@sha256:[0-9a-f]{64}) AS $1\$/\1/p" "${root}/log-filter/Dockerfile")
  echo "${stage:-$1: no stage with this name}"
}

# compare <release> <images of the release> <images in log-filter/Dockerfile>
compare() {
  local sources
  sources=$(sort -u <<<"$3")
  [[ ${sources} == "$2" ]] || fail "$1: it starts:"$'\n'"$2"$'\n'"log-filter/Dockerfile starts from:"$'\n'"$3"
}

images='select(.kind == "Deployment" or .kind == "DaemonSet" or .kind == "Job") | .spec.template.spec | (.containers[], .initContainers[]) | .image'

check_chart() {
  local release=$1 file values original own=() stages="" programs name value stage changed image
  file=$(chart_of "${release}")
  values="${platform}/values/${release}.yaml"
  original=$(helm template x "${file}" --values "${values}" | yq --no-doc "${images}" | grep . | sort -u)
  programs=$(rows "${release}")
  while read -r name value; do
    own+=(--set-string "${value}.repository=own.example/${name}" --set-string "${value}.tag=1")
    stage=$(stage_of "${name}")
    # A chart has no digest.
    stages+="${stage%@*}"$'\n'
  done <<<"${programs}"
  compare "${release}" "${original}" "${stages%$'\n'}"

  changed=$(helm template x "${file}" --values "${values}" "${own[@]}")
  while read -r image; do
    # The settings of Envoy Gateway also name an image, for the container next to each proxy.
    if grep -qF "${image}" <<<"${changed}"; then fail "${release}: a program still has the image ${image}"; fi
  done <<<"${original}"
}

# A program without a chart has its image and its digest in its manifest. tools/check-install.sh checks that install.sh replaces it.
check_manifest() {
  local release=$1 original programs name value stage stages=""
  original=$(yq --no-doc "${images}" "${platform}/${release}.yaml" | grep . | sort -u)
  programs=$(rows "${release}")
  while read -r name value; do
    [[ ${value} == - ]] || fail "${release}: it has no chart, so the value of ${name} in images.txt must be \"-\""
    stage=$(stage_of "${name}")
    stages+="${stage}"$'\n'
  done <<<"${programs}"
  compare "${release}" "${original}" "${stages%$'\n'}"
}

echo "== platform: each program with a wrong time has an own image"
releases=$(awk '$1 != "#" { print $2 }' "${platform}/images.txt" | sort -u)
for release in ${releases}; do
  if grep -qE "^${release} " "${platform}/charts.txt"; then check_chart "${release}"; else check_manifest "${release}"; fi
done

exit "${failed}"
