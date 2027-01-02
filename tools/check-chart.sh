#!/usr/bin/env bash
# Renders the Helm chart for a site with its own identity provider, and checks what this site needs.
set -euo pipefail
shopt -s inherit_errexit

root=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "${work}"' EXIT

echo "== chart: with an own identity provider, and with Keycloak"
failed=0
chart="${root}/deploy/chart"
fail() { echo "$1" >&2; failed=1; }

images=()
for name in config-api smtp-access admin-ui keycloak mta-in content-filter; do images+=(--set "images.${name}=x"); done

# render <output> [<more values>...]: sets "rendered" to "yes", or to "no" if the chart refuses the values.
render() {
  local output=$1
  shift
  if helm template f2 "${chart}" --namespace f2 --values "${root}/deploy/local/values.yaml" "${images[@]}" "$@" \
    >"${output}" 2>"${work}/error"; then
    rendered=yes
  else
    rendered=no
  fi
}

# count <pattern> [<file>]: the number of lines with the pattern. "grep" ends with 1 for no line, and with 2 for a fault.
count() { grep -c -- "$1" "${@:2}" || [[ $? == 1 ]]; }

# document <file> <kind> <name>: one object of the output.
document() {
  awk -v kind="kind: $2" -v name="  name: $3" 'BEGIN { RS = "\n---\n"; FS = "\n" } {
    found = 0
    for (i = 1; i <= NF; i++) if ($i == kind || $i == name) found++
    if (found == 2) print
  }' "$1"
}

# objects <file> <kinds>: all objects of these kinds, for example "Role|ClusterRole".
objects() {
  awk -v kind="^kind: ($2)\$" 'BEGIN { RS = "\n---\n"; FS = "\n" } {
    for (i = 1; i <= NF; i++) if ($i ~ kind) { print "---"; print; next }
  }' "$1"
}

# has <object> <fault> <text>...: the object has each text.
has() {
  local object=$1 fault=$2 wanted
  shift 2
  for wanted in "$@"; do
    [[ ${object} == *"${wanted}"* ]] || fail "${fault}: ${wanted}"
  done
}

# refuses <output> <fault> <other fault> <text> [<more values>...]: the chart refuses these values, and its error has the text.
refuses() {
  local output=$1 fault=$2 other=$3 text=$4
  shift 4
  render "${output}" "$@"
  if [[ ${rendered} == yes ]]; then
    fail "${fault}"
  elif ! grep -q "${text}" "${work}/error"; then
    fail "${other}: another error: $(<"${work}/error")"
  fi
}

own=(--set keycloak.enabled=false --set hosts.login= --set identityProvider.issuer=https://login.example.com/f2)
networks=(--set 'identityProvider.networks={192.0.2.0/24,2001:db8::/32}')

check_own_provider() {
  local part policy
  render "${work}/own" "${own[@]}" "${networks[@]}"
  if [[ ${rendered} == no ]]; then
    fail "own provider: $(<"${work}/error")"
    return
  fi
  if grep -nE '^ *(- )?(host|hosts|hostnames|dnsNames|hostname): .*""' "${work}/own"; then fail "own provider: an empty host name"; fi
  for part in admin-ui config-read config-write; do
    policy=$(document "${work}/own" NetworkPolicy "${part}-out-to-identity-provider")
    has "${policy}" "own provider: the policy of ${part} does not have" \
      "matchLabels: { app: \"${part}\" }" "policyTypes: [Egress]" "cidr: \"192.0.2.0/24\"" "cidr: \"2001:db8::/32\"" "port: 443 }"
  done
}

check_own_port() {
  local policy
  render "${work}/port" "${own[@]}" "${networks[@]}" --set identityProvider.port=8443
  if [[ ${rendered} == no ]]; then
    fail "own port: $(<"${work}/error")"
    return
  fi
  policy=$(document "${work}/port" NetworkPolicy admin-ui-out-to-identity-provider)
  [[ ${policy} == *"port: 8443 }"* ]] || fail "own port: the policy does not have it"
}

write_ca() { printf 'identityProvider:\n  certificateAuthority: |\n%s\n' "    ${2//$'\n'/$'\n    '}" >"$1"; }

# check_trust_of <part>: the part has the certificate of the company, and a new one restarts it.
check_trust_of() {
  local text other folder
  text=$(document "${work}/ca" Deployment "$1")
  other=$(document "${work}/other-ca" Deployment "$1")
  folder=$(sed -n '/^          name: trusted-certificates$/,/^        -/p' <<<"${text}")
  has "${folder}" "own CA: the folder of $1 does not have" \
    "secret: { name: test-ca, items: [{ key: tls.crt, path: test-ca.crt }] }" "configMap: { name: identity-provider-ca }"
  # Kubernetes replaces the pods only if their template changes. The programs read the folder only at their start.
  [[ ${text} != "${other}" ]] || fail "own CA: a new certificate does not restart $1"
}

# A provider whose certificate comes from the CA of the company. It compares with the output of check_own_provider.
check_own_ca() {
  local part name map worker own_worker company_ca='-----BEGIN CERTIFICATE-----
MIIBcompanyCA+/=
-----END CERTIFICATE-----'
  write_ca "${work}/ca.yaml" "${company_ca}"
  write_ca "${work}/other-ca.yaml" "${company_ca/company/another}"
  for name in ca other-ca; do
    render "${work}/${name}" "${own[@]}" "${networks[@]}" --values "${work}/${name}.yaml"
    if [[ ${rendered} == no ]]; then
      fail "own CA: $(<"${work}/error")"
      return
    fi
  done
  map=$(document "${work}/ca" ConfigMap identity-provider-ca | sed 's/^ *//')
  [[ ${map} == *"${company_ca}"* ]] || fail "own CA: no ConfigMap has the certificate"
  for part in admin-ui config-read config-write; do check_trust_of "${part}"; done
  worker=$(document "${work}/ca" Deployment config-worker)
  own_worker=$(document "${work}/own" Deployment config-worker)
  if [[ -z ${worker} ]]; then fail "own CA: no Deployment config-worker"; fi
  [[ ${worker} == "${own_worker}" ]] || fail "own CA: it changes config-worker"
}

# No part needs a volume provider: each volume is a folder on a server that the values name.
check_volumes() {
  local volume claims own_claims
  render "${work}/volumes" --set postgresql.server=database-server
  if [[ ${rendered} == no ]]; then
    fail "volumes: $(<"${work}/error")"
    return
  fi
  volume=$(document "${work}/volumes" PersistentVolume f2-database-0)
  has "${volume}" "volumes: the volume of the database does not have" \
    "path: /var/lib/f2/database" "name: database-postgresql-0" 'values: ["database-server"]' "persistentVolumeReclaimPolicy: Retain"
  claims=$(count '^  volumeClaimTemplates:$' "${work}/volumes")
  own_claims=$(count '^        storageClassName: f2-local$' "${work}/volumes")
  if [[ ${claims} == 0 ]]; then fail "volumes: no claim"; fi
  [[ ${own_claims} == "${claims}" ]] || fail "volumes: a claim needs a volume provider"
}

# proxies <file>: the name of each proxy.
proxies() { sed -n '/^kind: EnvoyProxy$/,/^spec:$/s/^  name: //p' "$1"; }

# Envoy cannot write the time of its own messages in the format of RFC 3339. Kubernetes writes the correct time before each line.
# These parts of a log format have no time: thread, level, name of the logger, place in the code, and text.
check_log_format() {
  local names proxy format
  names=$(proxies "$1")
  if [[ -z ${names} ]]; then fail "no proxy"; fi
  for proxy in ${names}; do
    format=$(document "$1" EnvoyProxy "${proxy}" | sed -n 's/^  extraArgs: \["--log-format", "\(.*\)"\]$/\1/p')
    if [[ ${format} != *%v* ]]; then
      fail "proxy ${proxy}: no log format"
    elif [[ ${format} =~ %[^tlng#v] ]]; then
      fail "proxy ${proxy}: the log format can have a time: ${format}"
    fi
  done
}

# The installation waits for this number, see install.sh. Only the DaemonSet has it: in its pods, each new release would restart them.
# Without a cluster, helm always gives the number 1. So a copy of the chart sets another one at the start of each template.
check_release_id() {
  local names proxy text found
  cp -R "${chart}" "${work}/release-chart"
  sed --in-place '1i {{- with set .Release "Revision" 7 }}{{ end }}' "${work}/release-chart/templates/"*.yaml
  chart="${work}/release-chart"
  render "${work}/release"
  chart="${root}/deploy/chart"
  if [[ ${rendered} == no ]]; then
    fail "release ID: $(<"${work}/error")"
    return
  fi
  names=$(proxies "${work}/release")
  if [[ -z ${names} ]]; then fail "release ID: no proxy"; fi
  for proxy in ${names}; do
    text=$(document "${work}/release" EnvoyProxy "${proxy}")
    found=$(count 'f2-release' <<<"${text}")
    if [[ ${found} != 1 ]] || ! grep -qE '^ {12}metadata: \{ annotations: \{ f2-release: "7" \} \}$' <<<"${text}"; then
      fail "proxy ${proxy}: its DaemonSet does not have the release ID, or its pods have it"
    fi
  done
}

# A proxy connects only to its own parts, to Envoy Gateway for its configuration, and to the cluster DNS for the address of Envoy Gateway.
# peers: the other side of one rule of a NetworkPolicy with its ports: a part, a proxy, or an address.
# shellcheck disable=SC2016 # No variable of the shell is in it.
peers='((.to // .from // []) | map((.podSelector.matchLabels.app // .podSelector.matchLabels.k8s-app // .podSelector.matchLabels.control-plane
        // (.podSelector.matchLabels."gateway.envoyproxy.io/owning-gateway-name" | select(.) | . + "-proxy") // .ipBlock.cidr // "other")
      + ((.podSelector.matchLabels."statefulset.kubernetes.io/pod-name" | select(.) | "/" + .) // "")) | join("+"))
    + ((.ports // []) | map(":" + ([.port, .endPort] | map(select(.)) | join("-"))) | join(""))'
# sort_peers: one line for all rules. A rule without the other side permits each address.
sort_peers() { sed 's/^\(:.*\)\?$/each-address\1/' | sort | tr '\n' ' '; }

# targets <file> <policy>: each target of the outgoing rules with its ports, e.g. "admin-ui:8443", or "mta-in/mta-in-0:25" for one pod.
# Kubernetes allows each address for a rule without a target. A target that is no address and no part of F2 or of the cluster is "other".
targets() {
  document "$1" NetworkPolicy "$2" | yq ".spec.egress[] | ${peers}" | sort_peers
}
# check_proxy_targets <file> <policy> <targets>
check_proxy_targets() {
  local text found
  text=$(document "$1" NetworkPolicy "$2")
  if [[ ${text} != *"policyTypes: [Ingress, Egress]"* ]]; then fail "$2: its outgoing traffic has no limit"; fi
  found=$(targets "$1" "$2")
  if [[ ${found% } != "$3" ]]; then fail "$2: it can connect to: ${found:-nothing on a list}"; fi
}

# Kubernetes adds a new pod to the targets of a proxy a moment after its start. A part that is ready earlier gets no connection.
check_wait_behind_proxy() {
  local part probes wait
  for part in admin-ui config-read config-write keycloak mta-in; do
    probes=$(document "$1" Deployment "${part}")
    probes+=$(document "$1" StatefulSet "${part}")
    # On one line: the wait of another probe does not count.
    wait=$'readinessProbe: \\{[^\n]* initialDelaySeconds: 3[ ,]'
    # Keycloak needs many seconds for its start, so its other probes wait for the first one.
    if [[ ${part} == keycloak ]]; then wait='startupProbe:'; fi
    [[ ${probes} =~ ${wait} ]] || fail "${part}: it is ready before its proxy can reach it"
  done
}

# BCP 195: TLS from the first byte comes before a plain start with an upgrade. Both forms: environment of an own service, address of Keycloak.
check_database_tls() {
  local wanted found
  wanted=$(count 'name: PGSSLMODE\|sslmode=' "$1")
  found=$(count 'name: PGSSLNEGOTIATION, value: direct }\|[?&]sslNegotiation=direct' "$1")
  [[ ${wanted} -ge 6 && ${found} == "${wanted}" ]] || fail "database: ${found} of ${wanted} clients start with TLS"
}

# The admin proxy speaks HTTPS with each part behind it, and checks its certificate. Each target of a route needs a policy with its own name.
check_https_behind_proxy() {
  local part parts policy workload
  parts=$(sed -n 's/^      backendRefs: \[{ name: \([a-z-]*\), port: 8443 }\]$/\1/p' "$1" | sort -u)
  if grep -E '^      backendRefs: ' "$1" | grep -v 'port: 8443 }\]$'; then fail "a route to a part has no HTTPS"; fi
  [[ ${parts//$'\n'/ } == "admin-ui config-read config-write keycloak" ]] || fail "HTTPS: the routes go to: ${parts}"
  for part in ${parts}; do
    policy=$(document "$1" BackendTLSPolicy "${part}")
    has "${policy}" "HTTPS: the policy of ${part} does not have" \
      "targetRefs: [{ group: \"\", kind: Service, name: ${part} }]" "hostname: ${part}.f2.svc" "caCertificateRefs: [{ group: \"\", kind: Secret, name: service-ca }]"
    workload=$(document "$1" Deployment "${part}")
    has "${workload}" "HTTPS: the certificate of ${part} does not have" \
      "csi.cert-manager.io/issuer-name: service-ca" "csi.cert-manager.io/dns-names: ${part}.f2.svc" "csi.cert-manager.io/key-size: \"384\"" \
      "csi.cert-manager.io/key-usages: digital signature,server auth"
  done
  policy=$(document "$1" EnvoyProxy admin)
  has "${policy}" "HTTPS: the admin proxy does not have" 'backendTLS: { minVersion: "1.2", maxVersion: "1.3", ecdhCurves: [X25519MLKEM768, P-384] }'
  if grep -nE 'KC_HTTP_ENABLED|- \{ containerPort: 8080 \}' "$1"; then fail "HTTPS: Keycloak has a port without TLS"; fi
}

# The optional Keycloak is behind the admin proxy, so no part needs a way to an outside provider.
check_keycloak() {
  local certificate
  render "${work}/keycloak"
  if [[ ${rendered} == no ]]; then
    fail "Keycloak: $(<"${work}/error")"
    return
  fi
  if grep -n 'out-to-identity-provider' "${work}/keycloak"; then fail "Keycloak: a way to an outside provider"; fi
  certificate=$(document "${work}/keycloak" Certificate admin-hosts)
  [[ ${certificate} == *'"login.f2.test"'* ]] || fail "Keycloak: its name is not in the certificate"
  check_log_format "${work}/keycloak"
  check_proxy_targets "${work}/keycloak" admin-proxy \
    "admin-ui:8443 config-read:8443 config-write:8443 envoy-gateway:18000 keycloak:8443 kube-dns:53:53"
  check_wait_behind_proxy "${work}/keycloak"
  check_database_tls "${work}/keycloak"
  check_https_behind_proxy "${work}/keycloak"
}

# All words of a page come from a file of texts (FR-015). So other texts in this file give another page, and no word of the first one stays.
check_error_page_texts() {
  local file=files/error-pages/en.json page text texts
  render "${work}/texts"
  page=$(document "${work}/texts" BackendTrafficPolicy admin-ui)
  has "${page}" "error page: the page does not have" '<html lang=\"en\">' "<h1>This page is not available</h1><p>Try again in a moment.</p>" \
    "<title>The request is not correct (Scrollout F2)</title>"
  if [[ ! -f ${chart}/${file} ]]; then
    fail "error page: its texts are not in ${file}"
    return
  fi
  cp -R "${chart}" "${work}/chart"
  # Each value of the file, but not its keys.
  sed --in-place --regexp-extended 's/(: *")[^"]*"/\1changed-text"/' "${work}/chart/${file}"
  chart="${work}/chart"
  render "${work}/other-texts"
  chart="${root}/deploy/chart"
  page=$(document "${work}/other-texts" BackendTrafficPolicy admin-ui)
  has "${page}" "error page: another text does not change" '<html lang=\"changed-text\">' "<title>changed-text (changed-text)</title>" \
    "<h1>changed-text</h1><p>changed-text</p>"
  texts=$(sed --regexp-extended --quiet 's/.*: *"([^"]{3,})".*/\1/p' "${chart}/${file}")
  while read -r text; do
    [[ ${page} != *">${text}"* ]] || fail "error page: a text is in the template too: ${text}"
  done <<<"${texts}"
}

# same <fault> <wanted> <found>: both texts are equal.
same() { [[ $3 == "$2" ]] || fail "$1: \"${3:-nothing}\", not \"$2\""; }

# value <file> <kind> <name> <expression>: a value of one object, or nothing if the object or the value is absent.
value() { document "$1" "$2" "$3" | yq "$4 // \"\""; }

# Port 25 of each server opens only on the mail address of this server, and its proxy uses only the parts of this server.
# The names have the number of the server in mailServers: Kubernetes refuses the dot of a server name in the name of a Service.
# check_mail_proxy <file> <number> <server> <address>
check_mail_proxy() {
  local file=$1 name="mail-$2" server=$3 address=$4 found
  local daemon_set=.spec.provider.kubernetes.envoyDaemonSet
  local port="${daemon_set}.patch.value.spec.template.spec.containers[0].ports"
  found=$(value "${file}" EnvoyProxy "${name}" "${daemon_set}.pod.nodeSelector.\"kubernetes.io/hostname\"")
  same "${name}: the node of its EnvoyProxy" "${server}" "${found}"
  found=$(value "${file}" EnvoyProxy "${name}" "${port} | map(.hostIP + \":\" + (.hostPort | tostring)) | join(\" \")")
  same "${name}: the address of its EnvoyProxy" "${address}:25" "${found}"
  # Without it, Envoy Gateway sends to the pods directly, and ignores internalTrafficPolicy of the Service.
  found=$(value "${file}" EnvoyProxy "${name}" .spec.routingType)
  same "${name}: the routing type of its EnvoyProxy" Service "${found}"
  found=$(value "${file}" Gateway "${name}" .spec.infrastructure.parametersRef.name)
  same "${name}: the EnvoyProxy of its Gateway" "${name}" "${found}"
  found=$(value "${file}" Gateway "${name}" '.spec.listeners | map(.name + ":" + (.port | tostring)) | join(" ")')
  same "${name}: the listeners of its Gateway" smtp:25 "${found}"
}

# The content filter has one pod on each mail server. The new pod starts before the old one stops.
# check_content_filter <file> <servers>
check_content_filter() {
  local found affinity=.spec.template.spec.affinity.nodeAffinity.requiredDuringSchedulingIgnoredDuringExecution
  found=$(document "$1" Deployment content-filter)
  if [[ -n ${found} ]]; then fail "content-filter: it is a Deployment"; fi
  found=$(value "$1" DaemonSet content-filter \
    "${affinity}.nodeSelectorTerms | map(.matchExpressions | map(.key + \" \" + .operator + \" \" + (.values | join(\" \"))) | join(\", \")) | join(\" or \")")
  same "content-filter: the nodes of its DaemonSet" "kubernetes.io/hostname In $2" "${found}"
  found=$(value "$1" DaemonSet content-filter '.spec.updateStrategy.rollingUpdate | "maxSurge " + (.maxSurge | tostring) + ", maxUnavailable " + (.maxUnavailable | tostring)')
  # Kubernetes refuses maxSurge with its default for maxUnavailable, which is 1.
  same "content-filter: the update of its DaemonSet" "maxSurge 1, maxUnavailable 0" "${found}"
  # With a name, Rspamd needs DNS at its start. If the lookup fails, it asks again only after about a minute, and each message gets a 4xx reply.
  found=$(value "$1" DaemonSet content-filter '.spec.template.spec.containers[0].env[] | select(.name == "RSPAMD_SMTP_ACCESS") | .value')
  # shellcheck disable=SC2016 # Kubernetes replaces this variable.
  same "content-filter: the address of smtp-access" '$(SMTP_ACCESS_SERVICE_HOST):8080' "${found}"
}

# check_volume <file> <volume> <server> <claim>: this volume is a folder of this server, and only for this claim. The claim has the number of its pod.
check_volume() {
  local found
  found=$(value "$1" PersistentVolume "$2" '.spec.nodeAffinity.required.nodeSelectorTerms
    | map(.matchExpressions | map(.key + " " + .operator + " " + (.values | join(" "))) | join(", ")) | join(" or ")')
  same "$2: the node of this volume" "kubernetes.io/hostname In $3" "${found}"
  found=$(value "$1" PersistentVolume "$2" .spec.claimRef.name)
  same "$2: the claim of this volume" "$4" "${found}"
}

# labels <file> <policy> <expression>: all labels that one selector of a policy needs.
labels() {
  value "$1" NetworkPolicy "$2" "$3 | ((.matchLabels // {}) | to_entries | map(.key + \"=\" + .value))
    + ((.matchExpressions // []) | map(.key + \" \" + .operator + \" \" + ((.values // []) | join(\" \")))) | sort | join(\", \")"
}

# The proxy of a server reaches only the mail server on the same server. The Service does not stop a call to the address of another pod.
# So the rules name the pod. Its volumes tie pod <number> to this server.
# check_mail_server_rules <file> <server> <number>
check_mail_server_rules() {
  local file=$1 server=$2 pod="mta-in-$3" policy="mail-proxy-$3" found
  local gateway="gateway.envoyproxy.io/owning-gateway-name=mail-$3"
  check_volume "${file}" "f2-settings-copy-$3" "${server}" "settings-copy-smtp-access-$3"
  check_volume "${file}" "f2-mail-queue-$3" "${server}" "queue-mta-in-$3"
  found=$(labels "${file}" "${policy}" .spec.podSelector)
  same "${policy}: the pods of this policy" "${gateway}" "${found}"
  check_proxy_targets "${file}" "${policy}" "envoy-gateway:18000 kube-dns:53:53 mta-in/${pod}:25"
  policy+=-to-mta-in
  found=$(labels "${file}" "${policy}" .spec.podSelector)
  same "${policy}: the pods of this policy" "app=mta-in, statefulset.kubernetes.io/pod-name=${pod}" "${found}"
  found=$(labels "${file}" "${policy}" '.spec.ingress[].from[].podSelector')
  same "${policy}: the source" "${gateway}" "${found}"
  found=$(value "${file}" NetworkPolicy "${policy}" '.spec.ingress | map(.ports | map(.port | tostring) | join(" ")) | join(" or ")')
  same "${policy}: the ports" 25 "${found}"
}

# Mail to an own address would go in a circle.
# check_next_hops <file> <addresses>
check_next_hops() {
  local found wanted
  wanted=$(printf '%s\n' 10.42.0.0/16 10.43.0.0/16 "${2// //32$'\n'}/32" | sort | paste -sd ' ')
  found=$(value "$1" NetworkPolicy mta-in-out-to-mail-servers '.spec.egress[].to[].ipBlock | select(.cidr == "0.0.0.0/0") | .except[]')
  found=$(sort <<<"${found}" | paste -sd ' ')
  same "mta-in-out-to-mail-servers: the addresses in except" "${wanted}" "${found}"
}

# check_server_names <file> <server>...: no name of an object and no label contains the name of a server.
check_server_names() {
  local server names
  names=$(yq '.. | select(tag == "!!map") | (.name, .labels[], .matchLabels[]) | select(tag == "!!str")' "$1")
  for server in "${@:2}"; do
    if grep -F -- "${server}" <<<"${names}" | sort -u; then fail "mail servers: a name or a label contains ${server}"; fi
  done
}

# check_mail_servers <server>=<address>...: the chart with these mail servers.
check_mail_servers() {
  local output="${work}/mail-servers-$#" entry part found json="" servers="" gateways="" policies="" number=0 addresses=172.30.43.10
  echo "-- mail servers: $#"
  for entry in "$@"; do
    json+="${json:+,}{\"name\":\"${entry%=*}\",\"address\":\"${entry#*=}\"}"
    servers+="${servers:+ }${entry%=*}"
    gateways+="${gateways:+ }mail-${number}"
    policies+="${policies:+ }mail-proxy-${number} mail-proxy-${number}-to-mta-in"
    addresses+=" ${entry#*=}"
    number=$((number + 1))
  done
  render "${output}" --set-json "mailServers=[${json}]"
  if [[ ${rendered} == no ]]; then
    fail "mail servers: $(<"${work}/error")"
    return
  fi
  found=$(proxies "${output}" | sort | paste -sd ' ')
  same "mail servers: the EnvoyProxies" "admin ${gateways}" "${found}"
  found=$(yq 'select(.kind == "Gateway") | .metadata.name' "${output}" | sed '/^---$/d' | sort | paste -sd ' ')
  same "mail servers: the Gateways" "admin ${gateways}" "${found}"
  number=0
  for entry in "$@"; do
    check_mail_proxy "${output}" "${number}" "${entry%=*}" "${entry#*=}"
    check_mail_server_rules "${output}" "${entry%=*}" "${number}"
    number=$((number + 1))
  done
  check_server_names "${output}" "${@%=*}"
  # Kubernetes adds all rules together, so a common one would open the way to each server again.
  found=$(yq 'select(.kind == "NetworkPolicy") | .metadata.name' "${output}" | { grep '^mail-proxy' || true; } | sort | paste -sd ' ')
  same "mail servers: the policies of the mail proxies" "${policies}" "${found}"
  # The database has its own server, which is "f2" in the values of the local system.
  check_volume "${output}" f2-database-0 f2 database-postgresql-0
  check_next_hops "${output}" "${addresses}"
  found=$(value "${output}" TCPRoute smtp '.spec.parentRefs | map(.name + ":" + .sectionName) | join(" ")')
  same "mail servers: the Gateways of the route smtp" "${gateways// /:smtp }:smtp" "${found}"
  for part in mta-in smtp-access content-filter; do
    found=$(value "${output}" Service "${part}" .spec.internalTrafficPolicy)
    same "${part}: internalTrafficPolicy of its Service" Local "${found}"
  done
  check_content_filter "${output}" "${servers}"
  # A next hop with one of these addresses would send mail in a circle. The order has no meaning.
  found=$(value "${output}" Deployment config-write '.spec.template.spec.containers[0].env[] | select(.name == "F2_GATEWAY_ADDRESSES") | .value')
  found=$(tr ',' '\n' <<<"${found}" | sort | paste -sd ' ')
  addresses=$(tr ' ' '\n' <<<"${addresses}" | sort | paste -sd ' ')
  same "config-write: F2_GATEWAY_ADDRESSES" "${addresses}" "${found}"
}

# network_peers <file> <part> <ingress or egress>: who can reach this part, or what it can reach. Kubernetes adds all policies of a part together.
network_peers() {
  objects "$1" NetworkPolicy | part=$2 namespace=f2 yq --no-doc "select((.metadata.namespace // strenv(namespace)) == strenv(namespace))
    | select((.spec.podSelector.matchLabels.app // strenv(part)) == strenv(part))
    | select((.spec.podSelector.matchExpressions // []) | all_c(.values | any_c(. == strenv(part)))) | .spec.$3[] | ${peers}" | sort_peers
}

# mesh_callers <file> <part>: each identity that the mesh lets in, with its ports. "!*" is a caller without an identity, such as a proxy.
mesh_callers() {
  objects "$1" AuthorizationPolicy | part=$2 yq --no-doc 'select((.spec.selector.matchLabels.app // strenv(part)) == strenv(part)) | .spec.rules[]
    | ((.from // []) | map((.source.principals // []) + ((.source.notPrincipals // []) | map("!" + .)) | join("+")) | join("+"))
      + ((.to // []) | map(":" + ((.operation.ports // ["each-port"]) | join(":"))) | join(""))' |
    sed 's|cluster.local/ns/f2/sa/||g' | sort_peers
}

# variable <file> <name>: each part with this variable, and its value. A value from a field of the pod is the name of the field.
variable() {
  objects "$1" 'Deployment|StatefulSet|DaemonSet|Job' | name=$2 yq --no-doc '.metadata.name as $part | .spec.template.spec
    | ((.containers // []) + (.initContainers // []))[] | (.env // [])[] | select(.name == strenv(name))
    | $part + "=" + (.value // .valueFrom.fieldRef.fieldPath // "other")' | sort | paste -sd ' '
}

# Each server sends its reports to config-write, and the control plane never connects to a server (FR-003, FR-038).
# The NetworkPolicies see only the port of the mesh, 15008. So the rules of the mesh check the real port.
check_report_connections() {
  local file=$1 part found health="169.254.7.127/32+fd16:9254:7127:1337:ffff:ffff:ffff:ffff/128"
  found=$(network_peers "${file}" config-write ingress)
  same "config-write: its callers in the NetworkPolicies" "${health} admin-proxy:8443 smtp-access:15008" "${found% }"
  found=$(mesh_callers "${file}" config-write)
  same "config-write: its callers in the mesh" "!*:8443 smtp-access:8081" "${found% }"
  found=$(network_peers "${file}" smtp-access ingress)
  same "smtp-access: its callers in the NetworkPolicies" "${health} content-filter:15008 mta-in:15008" "${found% }"
  found=$(mesh_callers "${file}" smtp-access)
  same "smtp-access: its callers in the mesh" "content-filter:8080 mta-in:10031:10032" "${found% }"
  found=$(network_peers "${file}" smtp-access egress)
  same "smtp-access: its targets" "config-read:15008 config-write:15008 kube-dns:53:53" "${found% }"
  # The Kubernetes API would be here with its address and port 6443.
  found=$(network_peers "${file}" config-worker egress)
  same "config-worker: its targets" "kube-dns:53:53 postgresql:15008" "${found% }"
  for part in config-read config-write; do
    found=$(network_peers "${file}" "${part}" egress)
    same "${part}: its targets" "admin-proxy:10443 kube-dns:53:53 postgresql:15008" "${found% }"
  done
  found=$(value "${file}" Service config-write '.spec.ports | map(.port) | sort | join(" ")')
  same "config-write: the ports of its Service" "8081 8443" "${found}"
  found=$(value "${file}" Service smtp-access '.spec.ports | map(.port) | sort | join(" ")')
  same "smtp-access: the ports of its Service" "8080 10031 10032" "${found}"
}

check_report_settings() {
  local file=$1 name found
  found=$(variable "${file}" F2_SERVER_NAME)
  same "F2_SERVER_NAME" "smtp-access=spec.nodeName" "${found}"
  found=$(variable "${file}" F2_REPORTS_ADDRESS)
  same "F2_REPORTS_ADDRESS" "smtp-access=http://config-write.f2.svc:8081" "${found}"
  found=$(variable "${file}" F2_REPORTS_PORT)
  same "F2_REPORTS_PORT" "config-write=8081" "${found}"
  for name in F2_STATE_PORT F2_NAMESPACE F2_MAIL_SERVERS; do
    found=$(variable "${file}" "${name}")
    if [[ -n ${found} ]]; then fail "${name}: a part still has it: ${found}"; fi
  done
}

# The only roles are for certificates: each part asks for its own one. No part has another right at the Kubernetes API (FR-003).
check_kubernetes_rights() {
  local file=$1 roles others binding role found
  # One line for each group of the API: the role, and the group.
  roles=$(objects "${file}" 'Role|ClusterRole' | yq --no-doc '.kind + "/" + .metadata.name + " " + (.rules[] | (.apiGroups // ["other"])[])')
  others=$(sed '/ \(policy\.\)\?cert-manager\.io$/d; s/ .*//' <<<"${roles}" | sort -u | paste -sd ' ')
  if [[ -n ${others} ]]; then fail "Kubernetes API: a role has a right that is not for certificates: ${others}"; fi
  found=$(objects "${file}" 'RoleBinding|ClusterRoleBinding' | yq --no-doc '.kind + "/" + .metadata.name + " " + .roleRef.kind + "/" + .roleRef.name')
  while read -r binding role; do
    if [[ " ${others} " == *" ${role} "* || $'\n'${roles} != *$'\n'"${role} "* ]]; then
      fail "Kubernetes API: ${binding} gives a right that is not for certificates"
    fi
  done <<<"${found}"
  found=$(value "${file}" Deployment config-worker '.spec.template.spec.automountServiceAccountToken | tostring')
  same "config-worker: automountServiceAccountToken" false "${found}"
}

check_reports() {
  render "${work}/reports"
  if [[ ${rendered} == no ]]; then
    fail "reports: $(<"${work}/error")"
    return
  fi
  check_report_connections "${work}/reports"
  check_report_settings "${work}/reports"
  check_kubernetes_rights "${work}/reports"
}

check_own_provider
check_own_port
check_error_page_texts
refuses "${work}/none" "own provider without its networks: the chart does not refuse it" "own provider without its networks" \
  'Set identityProvider.networks' "${own[@]}"
check_own_ca
if grep -n 'identity-provider-ca' "${work}/own"; then fail "public CA: the chart has a ConfigMap for another one"; fi
refuses "${work}/no-ca" "own CA: the chart does not refuse a value that is no certificate" "own CA, no certificate" \
  'Set identityProvider.certificateAuthority' "${own[@]}" "${networks[@]}" --set identityProvider.certificateAuthority=/etc/ssl/ca.crt
check_volumes
refuses "${work}/no-server" "no server for the database: the chart does not refuse it" "no server for the database" \
  'Set postgresql.server' --set postgresql.server=
check_keycloak
check_reports
check_release_id
check_mail_servers server-1=192.0.2.11
check_mail_servers server-1=192.0.2.11 mail-b.example.com=192.0.2.12
server_form='Set mailServers to a list with name and address'
refuses "${work}/old-servers" "mail servers as a list of names: the chart does not refuse it" "mail servers as a list of names" \
  "${server_form}" --set 'mailServers={server-1}'
# Without an address, port 25 would open on each network of the server.
refuses "${work}/no-address" "mail server without its address: the chart does not refuse it" "mail server without its address" \
  "${server_form}" --set-json 'mailServers=[{"name":"server-1"}]'

exit "${failed}"
