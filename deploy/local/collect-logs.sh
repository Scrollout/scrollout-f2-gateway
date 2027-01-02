#!/usr/bin/env bash
# Collects the logs and the state of the local system in a folder: collect-logs.sh <folder>
# It also works if the system started only in part. A log that is absent does not stop the others.
set -euo pipefail

folder=${1:?}
mkdir -p "${folder}/containers"
node_kubectl=(docker exec f2-node-1 kubectl --kubeconfig /kubeconfig/config)

# The log of Kubernetes itself is in "f2-node-1.log", and for the second server in "f2-node-2-1.log".
names=$(docker ps --all --filter label=com.docker.compose.project=f2 --format '{{.Names}}')
for name in ${names}; do
  docker logs "${name}" >"${folder}/containers/${name}.log" 2>&1 || true
done

# The logs of all pods of each server, and what the tests kept of removed pods. The names of the pods differ, so one folder is enough.
for name in f2-node-1 f2-node-2-1; do
  if [[ $'\n'${names}$'\n' != *$'\n'"${name}"$'\n'* ]]; then continue; fi
  running=$(docker inspect --format '{{.State.Running}}' "${name}")
  # A folder that does not exist is no fault.
  # shellcheck disable=SC2016 # The shell in the container reads these names.
  archive=(docker exec "${name}" sh -c 'cd /var/log && for name in pods f2-kept; do if [ -d "${name}" ]; then echo "${name}"; fi; done | xargs tar -c')
  # This also reads a server that is switched off. On a server that runs, it would stop at a file that grows.
  if [[ ${running} != true ]]; then archive=(docker cp "${name}:/var/log/." -); fi
  # "containers" has only links to the other files.
  "${archive[@]}" | tar -x -C "${folder}" --exclude ./containers || echo "Some logs of pods of ${name} are absent." >&2
done

{
  echo "== Processors, memory and disk"
  nproc
  free --mebi
  df --human-readable /
  echo "== Disk space of Docker"
  docker system df
  echo "== Containers"
  docker ps --all
  echo "== Pods"
  "${node_kubectl[@]}" get pods --all-namespaces --output wide || true
  echo "== Events of Kubernetes"
  "${node_kubectl[@]}" get events --all-namespaces --sort-by=.lastTimestamp || true
} >"${folder}/state.txt" 2>&1
