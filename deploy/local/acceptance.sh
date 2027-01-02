#!/usr/bin/env bash
# Runs all acceptance tests, or only some parts: acceptance.sh [<part> ...]. It starts the local system first, if it does not run.
# With TEST=<regular expression> in the environment, it runs only the tests with a matching name.
set -euo pipefail

root=$(cd "$(dirname "$0")/../.." && pwd)
cd "${root}"

# Parts that need two mail servers. The workflow on GitHub gives them their own runner.
two_server_parts=(server-networks)

# start.sh uses the same sign: this volume stays after a stop of the system.
servers=1
volumes=$(docker volume ls --quiet --filter name='^f2_node-2-volumes$')
if [[ -n ${volumes} ]]; then servers=2; fi

# Without names, all parts run.
check_servers() {
  local part needing=()
  if ((servers == 2)); then return; fi
  for part in "${two_server_parts[@]}"; do
    if (($# == 0)) || [[ " $* " == *" ${part} "* ]]; then needing+=("${part}"); fi
  done
  if ((${#needing[@]} == 0)); then return; fi
  cat >&2 <<END
These parts need two mail servers: ${needing[*]}. This local system has no second one, so no test started.
To start two servers:  make start MAIL_SERVERS=2
To run parts that need only one server, name them, for example:  make acceptance PART=deliver
END
  return 1
}
check_servers "$@"

if ! docker exec f2-node-1 kubectl --kubeconfig /kubeconfig/config --namespace f2 \
  wait --for=condition=Ready pod --field-selector=status.phase!=Succeeded --timeout=5s >/dev/null 2>&1; then
  MAIL_SERVERS=${servers} deploy/local/start.sh
fi
docker exec --env F2_TEST="${TEST:-}" f2-test-runner-1 bash /tests/run.sh "$@"
