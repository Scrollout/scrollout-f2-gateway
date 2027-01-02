#!/usr/bin/env bash
# Runs deploy/install.sh with false programs instead of a cluster, and checks its calls and what it prints.
# So the test needs no system, and the real temporary account of a system stays.
set -euo pipefail
shopt -s inherit_errexit

root=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "${work}"' EXIT
mkdir "${work}/bin" "${work}/applied"

# One program with several names. FAKE_ACCOUNT says what Keycloak answers.
# FAKE_VALUES: `broken` if nobody can read the values of the release.
# FAKE_PROXY: `old` for a proxy without its new settings, `stuck` for one that does not get ready, `absent` for one that does not exist yet.
# FAKE_GATEWAY: the Gateway of this proxy. Without a name in the selector, kubectl does not see that a proxy is absent.
# FAKE_DNS: `stuck` if the DNS cache does not get ready.
# FAKE_APPLIED: the folder for a copy of each applied file.
cat >"${work}/bin/helm" <<'FAKE'
#!/usr/bin/env bash
echo "${0##*/} $*" >>"${FAKE_CALLS}"

# proxy_fails <state>...: the proxy has one of these states, and the selector of the call includes it.
proxy_fails() {
  [[ " $* " == *" ${FAKE_PROXY:-} "* ]] || return 1
  [[ ${call} =~ owning-gateway-name=([a-z0-9-]+) ]] || [[ ${FAKE_PROXY} != absent ]] || return 1
  [[ ${BASH_REMATCH[1]:-${FAKE_GATEWAY}} == "${FAKE_GATEWAY}" ]]
}

# apply <options>...: keeps a copy of the file after -f or --filename. "-" is the input.
apply() {
  local copy
  copy=$(mktemp "${FAKE_APPLIED}/XXXXXX")
  while (($#)); do
    case "$1" in
      -f | --filename) cat "${2/#%-//dev/stdin}" >"${copy}"; shift ;;
      --filename=*) set -- "" --filename "${1#*=}" "${@:2}" ;;
    esac
    shift
  done
  if grep -q "name: node-local-dns" "${copy}"; then echo "applied node-local-dns" >>"${FAKE_CALLS}"; fi
}

call="${0##*/} $*"
case "${0##*/} $*" in
  "helm status"*) exit 1 ;;
  "helm --namespace f2 get values "*) if [[ ${FAKE_VALUES:-} == broken ]]; then echo "no values" >&2; exit 1; fi ;;
  "jq --raw-output .keycloak.enabled") echo true ;;
  "jq --raw-output .hosts."*) echo "${2#.hosts.}.example" ;;
  "kubectl --namespace f2 exec --stdin deploy/keycloak "*)
    case "${FAKE_ACCOUNT}" in
      exists) cat >>"${FAKE_CALLS}" ;;
      # The first connection to the database is closed.
      restarted) if [[ $(grep -c "exec --stdin deploy/keycloak " "${FAKE_CALLS}") == 1 ]]; then echo "[unknown_error]" >&2; exit 1; fi ;;
      absent) echo "Invalid user credentials [invalid_grant]" >&2; exit 1 ;;
      *) echo "Connection refused" >&2; exit 1 ;;
    esac ;;
  "jq --raw-output .revision") echo 7 ;;
  "kubectl --namespace envoy-gateway-system wait "*) if proxy_fails old absent; then exit 1; fi ;;
  "kubectl --namespace envoy-gateway-system rollout status "*) if proxy_fails stuck absent; then exit 1; fi ;;
  "kubectl --namespace kube-system get service kube-dns "*) echo 10.96.0.53 ;;
  "kubectl --namespace kube-system rollout status "*) if [[ ${FAKE_DNS:-} == stuck ]]; then exit 1; fi ;;
  "kubectl apply "* | "kubectl --namespace "*" apply "*) apply "$@" ;;
  # E.g. another way to look for the account.
  "kubectl --namespace f2 exec "*) echo "not in this test" >&2; exit 1 ;;
  *) cat >/dev/null ;;
esac
FAKE
chmod +x "${work}/bin/helm"
for name in kubectl jq sha256sum sleep; do ln -s helm "${work}/bin/${name}"; done

# The values files of a site with one mail server. The program yq is the real one.
programs=$(awk '$1 != "#" { print $1 }' "${root}/deploy/platform/images.txt")
{ echo "images:"; for name in ${programs}; do echo "  ${name}: registry.example:5000/${name}:1"; done; } >"${work}/images.yaml"
printf 'mailServers:\n  - { name: a, address: 192.0.2.1 }\n' >"${work}/one-server.yaml"
printf 'mailServers:\n  - { name: a, address: 192.0.2.1 }\n  - { name: mail-b.example.com, address: 192.0.2.2 }\n' >"${work}/two-servers.yaml"
site=("${work}/one-server.yaml" "${work}/images.yaml")
# The last file with a value wins, as in Helm.
site_with_two=("${site[@]}" "${work}/two-servers.yaml")

failed=0
fail() { echo "$1: $2" >&2; failed=1; }

# install <answer of Keycloak> [<values file>...]: writes the output, and sets "result" to "complete" or "failed".
# Without files, it is the site with one mail server.
install() {
  local files=("${@:2}")
  if ((${#files[@]} == 0)); then files=("${site[@]}"); fi
  : >"${work}/calls"
  rm -f "${work}/applied/"*
  if env PATH="${work}/bin:${PATH}" FAKE_ACCOUNT="$1" FAKE_CALLS="${work}/calls" FAKE_APPLIED="${work}/applied" F2_KUBECTL="docker exec node kubectl" \
    bash "${root}/deploy/install.sh" "${files[@]}" >"${work}/output" 2>&1 </dev/null; then
    result=complete
  else
    result=failed
  fi
}

# ends <case> <result>: the last installation has this result.
ends() { [[ ${result} == "$2" ]] || fail "$1" "the installation is ${result}, and not $2"; }

# has <case> <text>..., lacks <case> <text>...
has() { local text; for text in "${@:2}"; do grep -qF -- "${text}" "${work}/output" || fail "$1" "the output does not have: ${text}"; done; }
lacks() { local text; for text in "${@:2}"; do ! grep -qF -- "${text}" "${work}/output" || fail "$1" "the output has: ${text}"; done; }

always=("https://admin.example" "https://api.example" "https://login.example/admin" "For test systems only.")
account=("WARNING: The temporary account of Keycloak exists." "docker exec node kubectl --namespace f2 get secret keycloak-temporary-account")

check_with_account() {
  echo "== install: the output with the temporary account"
  install exists
  ends "with the account" complete
  has "with the account" "${always[@]}" "${account[@]}"
  # WCAG 2.2.1: Keycloak has no other place for the limits of its first realm.
  grep -qE "kcadm.sh update realms/master .*accessCodeLifespanLogin=86400 .*accessCodeLifespanUserAction=86400" "${work}/calls" ||
    fail "with the account" "the login pages of the realm master keep their short time limits"
}

check_without_account() {
  echo "== install: the output without the temporary account"
  install absent
  ends "without the account" complete
  has "without the account" "${always[@]}"
  lacks "without the account" "temporary account" "keycloak-temporary-account"
}

# After a restart of the database, the first request of Keycloak can fail.
check_restarted_database() {
  echo "== install: Keycloak answers only at the second try"
  install restarted
  ends "second try" complete
  has "second try" "${always[@]}" "${account[@]}"
}

# A silent end would hide that the account still exists.
check_no_answer() {
  local tries
  echo "== install: no answer of Keycloak"
  install broken
  ends "no answer" failed
  has "no answer" "Connection refused"
  tries=$(grep -c "exec --stdin deploy/keycloak " "${work}/calls")
  [[ ${tries} == 3 ]] || fail "no answer" "the installation does not try 3 times"
}

# The first wait is 2 to 4 s, and the second one 4 to 8 s. With a fixed wait, all callers would come back at the same moment.
check_waits() {
  local round calls waits=() different
  echo "== install: the waits between the tries are random and grow"
  for round in 1 2 3; do
    install broken
    calls=$(sed -n 's/^sleep //p' "${work}/calls")
    [[ ${calls//$'\n'/ } =~ ^([23]\.[0-9]{3}|4\.000)\ ([4-7]\.[0-9]{3}|8\.000)$ ]] ||
      fail "waits" "round ${round} does not have two growing waits: ${calls}"
    waits+=("${BASH_REMATCH[1]:-}")
  done
  different=$(printf '%s\n' "${waits[@]}" | sort -u | wc -l)
  ((different > 1)) || fail "waits" "each wait is the same: ${waits[*]}"
}

# Without the values, nobody knows if Keycloak is there. A normal end would hide the warning.
check_no_values() {
  echo "== install: nobody can read the values of the release"
  FAKE_VALUES=broken install exists
  ends "no values" failed
  has "no values" "no values"
}

# check_proxies_of <case> <values file>...: the admin proxy and the proxy of each mail server of these files.
# Envoy Gateway replaces the pods only after the end of "helm upgrade". Until then, the old ones are ready.
# The Gateway of a mail server has the number of this server in mailServers, and not its name, which can have a dot.
# Each proxy has its own wait: one wait for all of them does not see a proxy that does not exist yet.
check_proxies_of() {
  local name=$1 calls calls_of_proxy gateway selector
  shift
  install absent "$@"
  ends "${name}" complete
  calls=$(sed -n '/^helm upgrade --install f2 /,$ { /--namespace envoy-gateway-system/p }' "${work}/calls")
  for gateway in admin "${gateways[@]}"; do
    selector="gateway\.envoyproxy\.io/owning-gateway-name=${gateway}"
    # The calls for several proxies can run at the same time. Only the order for one proxy counts.
    calls_of_proxy=$(grep -E "${selector}( |,|\$)" <<<"${calls}" || [[ $? == 1 ]])
    [[ ${calls_of_proxy} =~ ^[^$'\n']*\ wait\ [^$'\n']*f2-release}=7\ [^$'\n']*$'\n'[^$'\n']*\ rollout\ status\ [^$'\n']*$ ]] ||
      fail "${name}" "no wait for the new settings of the proxy ${gateway}, then for its pods: ${calls_of_proxy:-${calls}}"
  done
}

check_proxies() {
  local state gateway gateways
  echo "== install: each proxy gets its new settings"
  gateways=(mail-0)
  check_proxies_of "proxies, one server" "${site[@]}"
  gateways=(mail-0 mail-1)
  check_proxies_of "proxies, two servers" "${site_with_two[@]}"
  for state in old stuck absent; do
    for gateway in admin "${gateways[@]}"; do
      FAKE_PROXY=${state} FAKE_GATEWAY=${gateway} install absent "${site_with_two[@]}"
      ends "proxy ${gateway}: ${state}" failed
      lacks "proxy ${gateway}: ${state}" "All parts are ready"
    done
  done
}

# A proxy that restarts gets its route from an instance of Envoy Gateway. So each mail server has one, and no two are on the same server.
check_envoy_gateway() {
  local spread
  echo "== install: one instance of Envoy Gateway for each mail server"
  install absent
  instances "one server" 1
  install absent "${site_with_two[@]}"
  instances "two servers" 2
  spread=$(yq '.deployment.pod.topologySpreadConstraints[]
    | [.topologyKey, .whenUnsatisfiable, .maxSkew, .labelSelector.matchLabels.control-plane] | join(" ")' "${root}/deploy/platform/values/envoy-gateway.yaml")
  [[ ${spread} == "kubernetes.io/hostname DoNotSchedule 1 envoy-gateway" ]] ||
    fail "Envoy Gateway" "its instances can run on the same server: ${spread:-no topologySpreadConstraints}"
}

# instances <case> <number>: the last installation sets this number.
instances() {
  grep -qE "^helm upgrade --install envoy-gateway .*--set deployment\.replicas=$2( |$)" "${work}/calls" ||
    fail "Envoy Gateway, $1" "the installation does not set deployment.replicas=$2"
}

# line_of <regular expression>: the number of the first call with it, or nothing.
line_of() { grep -nE -m 1 -- "$1" "${work}/calls" | cut -d: -f1 || true; }

# The cluster DNS can run on another server. So each server has a DNS cache, before the first part of F2 starts.
check_dns_cache() {
  local applied ready f2 cache found
  echo "== install: the DNS cache of each server"
  install absent
  ends "DNS cache" complete
  applied=$(line_of '^applied node-local-dns$')
  if [[ -z ${applied} ]]; then
    fail "DNS cache" "the installation does not apply NodeLocal DNSCache"
    return
  fi
  ready=$(line_of '^kubectl --namespace kube-system rollout status daemonset[ /]node-local-dns( |$)')
  f2=$(line_of '^helm upgrade --install f2 ')
  ((applied < ${ready:-0} && ${ready:-0} < f2)) || fail "DNS cache" "the installation does not wait for it before it installs F2"
  cache=$(dns_cache)
  # The pods ask the address of the cluster DNS, so the cache must listen there.
  found=$(yq '.spec.template.spec.containers[] | select(.name == "node-cache") | .args | join(" ")' <<<"${cache}")
  [[ " ${found} " == *" -localip 169.254.20.10,10.96.0.53 "* ]] || fail "DNS cache" "it does not listen on the address of the cluster DNS: ${found}"
  # The cluster DNS can be on a server that is not reachable. So it gets only the names of the cluster, not those of client addresses.
  found=$(cat "${work}/applied/"* | grep -cE 'forward \. __PILLAR__CLUSTER__DNS__' || true)
  [[ ${found} == 1 ]] || fail "DNS cache" "${found} zones ask the cluster DNS, not only the names of the cluster"
  # The program itself replaces the other two names, __PILLAR__CLUSTER__DNS__ and __PILLAR__UPSTREAM__SERVERS__.
  found=$(cat "${work}/applied/"* | grep -oE '__PILLAR__(LOCAL__DNS|DNS__SERVER|DNS__DOMAIN)__' | sort -u || true)
  [[ -z ${found} ]] || fail "DNS cache" "the applied file still has: ${found}"
  FAKE_DNS=stuck install absent
  ends "DNS cache: stuck" failed
  lacks "DNS cache: stuck" "All parts are ready"
}

# dns_cache: the DaemonSet of the DNS cache, as the last installation applied it.
dns_cache() {
  local file
  for file in "${work}/applied/"*; do yq 'select(.kind == "DaemonSet" and .metadata.name == "node-local-dns")' "${file}"; done
}

# Without its own image, a platform program writes times in a wrong format. So a missing name must not stay silent.
# A program without a chart has "-" as its value of the chart. Its image is in the manifest.
check_images() {
  local name release value cache="" found
  echo "== install: the platform programs get their own images"
  install absent
  ends "images" complete
  while read -r name release value; do
    if [[ -z ${name} || ${name} == "#" ]]; then continue; fi
    if [[ ${release} == node-local-dns && ${value} == - ]]; then cache=${name}; continue; fi
    grep -qE "^helm upgrade --install ${release} .*--set-string ${value}.repository=registry.example:5000/${name} --set-string ${value}.tag=1( |$)" "${work}/calls" ||
      fail "images" "${release} does not get the image ${name}"
  done <"${root}/deploy/platform/images.txt"
  check_no_image cert-manager-controller
  if [[ -z ${cache} ]]; then
    fail "images" "deploy/platform/images.txt has no image for node-local-dns, and its log has a wrong time"
    return
  fi
  install absent
  found=$(dns_cache | yq '.spec.template.spec.containers[] | select(.name == "node-cache") | .image')
  [[ ${found} == "registry.example:5000/${cache}:1" ]] || fail "images" "node-local-dns does not get the image ${cache}: ${found:-no image}"
  check_no_image "${cache}"
}

# check_no_image <name>: the values files do not have this image.
check_no_image() {
  yq "del(.images.\"$1\")" "${work}/images.yaml" >"${work}/no-image.yaml"
  install absent "${work}/one-server.yaml" "${work}/no-image.yaml"
  ends "no image $1" failed
  has "no image $1" "Set images.$1"
  lacks "no image $1" "All parts are ready"
}

check_with_account
check_without_account
check_restarted_database
check_no_answer
check_waits
check_no_values
check_proxies
check_envoy_gateway
check_dns_cache
check_images

if ((failed)); then
  echo "The last output:" >&2
  cat "${work}/output" >&2
  exit 1
fi
