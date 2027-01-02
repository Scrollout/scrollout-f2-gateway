#!/usr/bin/env bash
# Builds and starts the complete local test system. It asks no question. A second start keeps all data.
# With MAIL_SERVERS=2 in the environment, it has two mail servers.
set -euo pipefail

root=$(cd "$(dirname "$0")/../.." && pwd)
cd "${root}"
compose=(docker compose --file deploy/local/compose.yaml)
# Without this address, only a browser on this machine reaches the pages.
if [[ -n ${LAN_ADDRESS:-} ]]; then compose+=(--file deploy/local/compose.lan.yaml); fi
values=(deploy/local/values.yaml)
nodes=(node)

# Linux gives all programs of root together this number of inotify instances. One server uses most of the default, 128.
check_inotify() {
  local needed=256 present
  present=$(</proc/sys/fs/inotify/max_user_instances)
  if ((present >= needed)); then return; fi
  cat >&2 <<END
Two servers need ${needed} inotify instances, and this computer permits ${present}. Nothing started.
Raise the limit until the next restart of the computer, then start again:
  sudo sysctl fs.inotify.max_user_instances=${needed}
END
  return 1
}

# The second server can have mail that waits. A start with one server would hide it, so it changes nothing.
check_one_server() {
  local volumes
  volumes=$(docker volume ls --quiet --filter name='^f2_node-2-volumes$')
  if [[ -z ${volumes} ]]; then return; fi
  cat >&2 <<'END'
This local system has two servers, and the second one can have mail that waits. Nothing started or changed.
To start both servers:             make start MAIL_SERVERS=2
To change to one server:           make remove, then make start. This deletes all data.
END
  return 1
}

case "${MAIL_SERVERS:-1}" in
  1) check_one_server ;;
  2)
    check_inotify
    compose+=(--profile two-servers)
    values+=(deploy/local/values-two-servers.yaml)
    nodes+=(node-2)
    ;;
  *)
    echo "MAIL_SERVERS can be 1 or 2." >&2
    exit 1
    ;;
esac

cache="${root}/.cache/start"
mkdir -p "${cache}" .cache/charts

F2_NODE_FILES=$(cat deploy/local/{k3s-config.yaml,k3s-agent-config.yaml,firewall.sh,start-node.sh} | sha256sum | cut -c1-12)
export F2_NODE_FILES

say() { echo "==> $*"; }

# Name in the values file, and directory of the Dockerfile.
images=(config-api smtp-access admin-ui keycloak mta-in content-filter)
# Platform programs with a log filter. Each one is a target of log-filter/Dockerfile.
names=$(awk '$1 != "#" { print $1 }' deploy/platform/images.txt)
mapfile -t programs <<<"${names}"
# The own images of the pods that run on a server without the control plane.
mail_path=(smtp-access mta-in content-filter k8s-dns-node-cache envoy-gateway cert-manager-csi-driver csi-node-driver-registrar livenessprobe)

# build_image <name> <directory> [<more options>]
# Without provenance, the same content always has the same ID. So an unchanged part does not restart.
build_image() {
  docker build --quiet --provenance=false --iidfile "${cache}/$1.id" --tag "f2-$1" "${@:3}" "$2" >/dev/null
}

build_images() {
  local name pids=() pid
  for name in "${images[@]}"; do
    build_image "${name}" "${name}" &
    pids+=($!)
  done
  for name in "${programs[@]}"; do
    build_image "${name}" log-filter --target "${name}" &
    pids+=($!)
  done
  "${compose[@]}" build --quiet test-runner &
  pids+=($!)
  for pid in "${pids[@]}"; do wait "${pid}"; done
}

node_kubectl=("${compose[@]}" exec -T node kubectl --kubeconfig /kubeconfig/config)

start_nodes() {
  # The health check of each node says when Kubernetes is ready.
  "${compose[@]}" up --detach --wait --wait-timeout 180 --remove-orphans --quiet-pull 2>"${cache}/compose.log" || {
    cat "${cache}/compose.log" >&2
    echo "The local system did not start. See: docker compose -f deploy/local/compose.yaml logs ${nodes[*]}" >&2
    if ((${#nodes[@]} > 1)); then echo "If you cut off a server, connect it first: deploy/local/server.sh connect f2-2" >&2; fi
    return 1
  }
}

# load_image <node> <name> <tag>: loads an image into a node that does not have it.
load_image() {
  local found
  found=$("${compose[@]}" exec -T "$1" ctr images ls --quiet "name==$3")
  if [[ -n ${found} ]]; then return; fi
  docker tag "f2-$2" "$3"
  docker save "$3" | "${compose[@]}" exec -T "$1" ctr images import - >/dev/null
  docker rmi "$3" >/dev/null
}

# Gives each image the first 12 characters of its ID as its tag, loads it into the nodes, and writes the values file.
load_images() {
  local name id tag
  echo "images:" >"${cache}/images.yaml"
  for name in "${images[@]}" "${programs[@]}"; do
    id=$(<"${cache}/${name}.id")
    tag="docker.io/library/f2-${name}:${id:7:12}"
    load_image node "${name}" "${tag}"
    if ((${#nodes[@]} > 1)) && [[ " ${mail_path[*]} " == *" ${name} "* ]]; then load_image node-2 "${name}" "${tag}"; fi
    echo "  ${name}: ${tag}" >>"${cache}/images.yaml"
  done
}

print_mail_addresses() {
  local node
  echo "Mail address of each server, port 25:"
  for node in "${nodes[@]}"; do
    docker inspect --format '  {{printf "%-5s" .Config.Hostname}} {{(index .NetworkSettings.Networks "f2_f2-mail").IPAddress}}' "f2-${node}-1"
  done
}

install_release() {
  local user group
  user=$(id -u)
  group=$(id -g)
  docker run --rm --user "${user}:${group}" --network f2_f2-admin \
    --volume f2_kubeconfig:/kubeconfig:ro --volume "${root}:/src" --workdir /src \
    --env HOME=/tmp --env F2_KUBECTL="docker exec f2-node-1 kubectl --kubeconfig /kubeconfig/config" \
    --env KUBECONFIG=/kubeconfig/config --env F2_CHART_CACHE=/src/.cache/charts \
    "${INSTALLER_IMAGE:?}" deploy/install.sh "${values[@]}" .cache/start/images.yaml
}

say "Building the images"
build_images
say "Starting Kubernetes and the test servers"
start_nodes
load_images
# The cluster DNS answers for the names of the test servers.
"${node_kubectl[@]}" apply --filename - <deploy/local/dns.yaml >/dev/null
install_release

"${node_kubectl[@]}" --namespace f2 get secret test-ca --output 'go-template={{index .data "tls.crt" | base64decode}}' >"${cache}/test-ca.crt"
echo
print_mail_addresses
if [[ -n ${LAN_ADDRESS:-} ]]; then
  echo "Line for the hosts file of each computer with a browser:"
else
  echo "For a browser on another computer: make start LAN_ADDRESS=<address of this machine>"
  echo "Line for /etc/hosts, for a browser on this machine:"
fi
echo "  ${LAN_ADDRESS:-172.30.43.10} admin.f2.test api.f2.test login.f2.test"
echo "Certificate of the test CA, for the browser: ${cache}/test-ca.crt"
