#!/usr/bin/env bash
# Runs in the test runner: run.sh [<part> ...]. F2_TEST selects tests by their names.
set -euo pipefail
cd /tests

# The reports belong to the owner of the repository, not to root.
give_back() {
  local name
  for name in test-results playwright-report node_modules; do
    if [[ -e ${name} ]]; then chown -R --reference=package.json "${name}"; fi
  done
}
trap give_back EXIT

[[ -d node_modules ]] || npm ci --no-audit --no-fund --loglevel=error

# Programs and the browser check the certificates of the admin hosts with the test CA.
export NODE_EXTRA_CA_CERTS=/tmp/test-ca.crt
kubectl --namespace f2 get secret test-ca --output 'go-template={{index .data "tls.crt" | base64decode}}' >"${NODE_EXTRA_CA_CERTS}"
rm -rf "${HOME}/.pki/nssdb"
mkdir -p "${HOME}/.pki/nssdb"
certutil -d "sql:${HOME}/.pki/nssdb" -N --empty-password
certutil -d "sql:${HOME}/.pki/nssdb" -A -t C,, -n f2-test-ca -i "${NODE_EXTRA_CA_CERTS}"

# Only the part "networks" needs no account.
if [[ $* != networks ]]; then node lib/check-temporary-account.ts; fi

# In a run with several parts, the part "logs" checks what the others leave.
if (($# != 1)); then
  rm -f /tmp/f2-used-secrets
  servers=$(docker ps --format '{{.Names}}' | grep -xE 'f2-node(-2)?-1')
  for server in ${servers}; do docker exec "${server}" rm -rf /var/log/f2-kept; done
fi

options=()
if [[ -n ${F2_TEST:-} ]]; then
  # Playwright runs all tests of the parts before a selected test, also if their names do not match. "--no-deps" stops that.
  # Without that order, one worker makes sure that a test that stops a helper runs alone.
  options=(--grep "${F2_TEST}" --no-deps --workers=1)
fi
F2_PARTS="$*" npx playwright test "${options[@]}"
