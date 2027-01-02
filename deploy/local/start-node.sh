#!/bin/sh
# Starts a K3s node, with the role in F2_NODE_ROLE: server or agent. The packet filter is active before the first port opens.
set -eu
export PATH="${PATH}:/bin/aux"

mount --make-rshared /
mkdir -p /var/lib/f2/settings-copy /var/lib/f2/mail-queue
if [ "${F2_NODE_ROLE:?}" = server ]; then
  mkdir -p /var/lib/f2/database
  # The second node reads the token from the same volume. A complete file replaces an absent one in one step.
  if [ ! -e /join-token/token ]; then
    (umask 077 && xxd -l 32 -p -c 64 /dev/urandom >/join-token/new)
    mv /join-token/new /join-token/token
  fi
fi
sh /etc/f2/firewall.sh

# K3s writes lines such as "I1228 12:51:13.666198    1 a.go:1] text", and has no setting for the time. This removes it.
# K3s must be the first process of the container, so its output goes through a pipe with a name.
mkfifo /run/k3s-log
awk '/^[IWEF][0-9][0-9][0-9][0-9] [0-9][0-9]:[0-9][0-9]:[0-9][0-9]\.[0-9]+ / { sub(/ [0-9:.]+ +/, " "); sub(/[0-9]+/, "") } { print; fflush() }' </run/k3s-log &
if [ "${F2_NODE_ROLE}" = agent ]; then set -- --server "https://${F2_OTHER_NODE:?}:6443"; fi
exec k3s "${F2_NODE_ROLE}" "$@" >/run/k3s-log 2>&1
