#!/bin/sh
# firewall.sh [start]: drops all incoming traffic of the node that is not on this list.
# firewall.sh cut-off: also drops all traffic of the admin network, in both directions. The mail network stays open.
# firewall.sh connect: ends the cut.
# PREROUTING sees each packet before Kubernetes changes its address. INPUT does not see the ports of pods.
# compose.yaml sets the role and the addresses of the node.
set -eu
export PATH="${PATH}:/bin/aux"

# A cut stays after a restart of the node. It ends with "connect" or with a new container.
cut_file=/etc/f2/cut-off

filter() {
  command=$1
  "${command}" -t mangle -N F2-FILTER 2>/dev/null || "${command}" -t mangle -F F2-FILTER
  "${command}" -t mangle -A F2-FILTER -m conntrack --ctstate ESTABLISHED,RELATED -j RETURN
}

attach() {
  command=$1
  "${command}" -t mangle -A F2-FILTER -j DROP
  for interface in mail0 admin0; do
    "${command}" -t mangle -C PREROUTING -i "${interface}" -j F2-FILTER 2>/dev/null ||
      "${command}" -t mangle -A PREROUTING -i "${interface}" -j F2-FILTER
  done
}

allow() {
  interface=$1 address=$2 port=$3
  iptables -t mangle -A F2-FILTER -i "${interface}" -d "${address}" -p tcp --dport "${port}" -j RETURN
}

allow_other_node() {
  protocol=$1 port=$2
  iptables -t mangle -A F2-FILTER -i admin0 -s "${F2_OTHER_NODE:?}" -d "${F2_ADMIN_ADDRESS:?}" -p "${protocol}" --dport "${port}" -j RETURN
}

start() {
  filter iptables
  allow mail0 "${F2_MAIL_ADDRESS:?}" 25
  if [ "${F2_NODE_ROLE:?}" = server ]; then
    allow admin0 "${F2_ADMIN_ADDRESS:?}" 443
    # The Kubernetes API, for the installation, the test runner and the other node.
    allow admin0 "${F2_ADMIN_ADDRESS:?}" 6443
  fi
  # The network of the pods (VXLAN), and the kubelet.
  allow_other_node udp 8472
  allow_other_node tcp 10250
  attach iptables

  # No service uses IPv6 here. Neighbor Discovery and the errors of RFC 4890 stay open.
  filter ip6tables
  ip6tables -t mangle -A F2-FILTER -p icmpv6 -j RETURN
  attach ip6tables
}

# The first rule of each direction. It comes before the rule for established connections.
# Kubernetes changes its rules at the same time, so each command waits for its turn.
cut_off() {
  for command in iptables ip6tables; do
    "${command}" -w 10 -t mangle -C PREROUTING -i admin0 -j DROP 2>/dev/null ||
      "${command}" -w 10 -t mangle -I PREROUTING -i admin0 -j DROP
    # POSTROUTING also sees the packets of the pods.
    "${command}" -w 10 -t mangle -C POSTROUTING -o admin0 -j DROP 2>/dev/null ||
      "${command}" -w 10 -t mangle -I POSTROUTING -o admin0 -j DROP
  done
  touch "${cut_file}"
}

connect() {
  rm -f "${cut_file}"
  for command in iptables ip6tables; do
    if "${command}" -w 10 -t mangle -C PREROUTING -i admin0 -j DROP 2>/dev/null; then
      "${command}" -w 10 -t mangle -D PREROUTING -i admin0 -j DROP
    fi
    if "${command}" -w 10 -t mangle -C POSTROUTING -o admin0 -j DROP 2>/dev/null; then
      "${command}" -w 10 -t mangle -D POSTROUTING -o admin0 -j DROP
    fi
  done
}

case "${1:-start}" in
  start)
    start
    if [ -e "${cut_file}" ]; then cut_off; fi
    ;;
  cut-off) cut_off ;;
  connect) connect ;;
  *)
    echo "Unknown command: $1" >&2
    exit 1
    ;;
esac
