#!/usr/bin/env bash
# Causes a fault of one mail server of the local system, or ends it: server.sh <command> <server>
#   cut-off      The server loses the admin network, and keeps the mail network. This stays after a restart of the server.
#   connect      Ends the cut.
#   switch-off   Stops the complete server.
#   switch-on    Starts it, and waits until Kubernetes uses it again.
#   delete-copy  Deletes the settings copy. It also works on a server that is switched off.
# A second run of a command has the same effect as the first one.
set -euo pipefail
shopt -s inherit_errexit

usage="Use: server.sh cut-off|connect|switch-off|switch-on|delete-copy f2|f2-2"

fail() {
  echo "$*" >&2
  exit 1
}

# state <field>: a value of the container, such as Running.
state() { docker inspect --format "{{.State.$1}}" "${container}"; }

need_running() {
  local running
  running=$(state Running)
  [[ ${running} == true ]] || fail "${server} is switched off. Switch it on first: server.sh switch-on ${server}"
}

set_cut() {
  need_running
  docker exec "${container}" sh /etc/f2/firewall.sh "$1"
}

switch_off() {
  docker stop "${container}" >/dev/null
}

switch_on() {
  local cut health="" end=$((SECONDS + 180))
  docker start "${container}" >/dev/null
  cut=$(docker exec "${container}" sh -c 'if [ -e /etc/f2/cut-off ]; then echo yes; fi')
  # Kubernetes does not see a server that is cut off, so its health check cannot pass.
  if [[ ${cut} == yes ]]; then
    echo "${server} runs, but it is still cut off. To end this: server.sh connect ${server}"
    return
  fi
  while [[ ${health} != healthy ]]; do
    ((SECONDS < end)) || fail "${server} did not get ready in 180 seconds. See: docker logs ${container}"
    sleep 1
    health=$(state Health.Status)
  done
}

delete_copy() {
  local running image
  running=$(state Running)
  if [[ ${running} == true ]]; then
    # A frozen program cannot write the copy again. Kubernetes then starts it without the copy, also on a server that is cut off.
    docker exec --interactive "${container}" sh -eu <<'END'
      folder=/var/lib/f2/settings-copy
      processes=""
      # A server that started during a cut has no containers yet, and no containerd.
      if pidof containerd >/dev/null; then
        containers=$(crictl ps --quiet --name '^smtp-access$')
        for id in ${containers}; do
          process=$(crictl inspect --output go-template --template '{{.info.pid}}' "${id}")
          processes="${processes} ${process}"
        done
      fi
      for process in ${processes}; do kill -STOP "${process}"; done
      result=0
      find "${folder}" -mindepth 1 -delete || result=1
      for process in ${processes}; do kill -KILL "${process}"; done
      exit "${result}"
END
  else
    image=$(docker inspect --format '{{.Config.Image}}' "${container}")
    docker run --rm --pull never --network none --volumes-from "${container}" --entrypoint find "${image}" \
      /var/lib/f2/settings-copy -mindepth 1 -delete
  fi
}

(($# == 2)) || fail "${usage}"
server=$2
# The containers of compose.yaml.
case "${server}" in
  f2) container=f2-node-1 ;;
  f2-2) container=f2-node-2-1 ;;
  *) fail "Unknown server: ${server}. ${usage}" ;;
esac
docker inspect "${container}" >/dev/null 2>&1 || fail "The local system has no server ${server}. Start it first: make start MAIL_SERVERS=2"

case "$1" in
  cut-off | connect) set_cut "$1" ;;
  switch-off) switch_off ;;
  switch-on) switch_on ;;
  delete-copy) delete_copy ;;
  *) fail "Unknown command: $1. ${usage}" ;;
esac
