#!/bin/bash
# acreetionious-vpn-up.sh — Riseup OpenVPN inside a dedicated network
# namespace, exposing ONLY a SOCKS5 endpoint (microsocks) on a veth
# pair for the acreetionious service. The host default route and every
# other service are untouched: the namespace's traffic leaves via the
# tunnel, and the tunnel's own packets leave via a masquerade rule
# scoped to the veth subnet (10.99.0.0/30) only.
#
# Fail-closed: if OpenVPN dies, this script exits (systemd restarts
# it); while it is down the SOCKS endpoint is gone with the namespace,
# so proxied clients fail instead of egressing direct.
set -u
NS=acrvpn
VETH_H=veth-acr0
VETH_N=veth-acr1
CONF=/etc/acreetionious-vpn/openvpn.conf
OVPN_PID=""
SOCK_PID=""

cleanup() {
    [ -n "$SOCK_PID" ] && kill "$SOCK_PID" 2>/dev/null
    [ -n "$OVPN_PID" ] && kill "$OVPN_PID" 2>/dev/null
    iptables -D FORWARD -i "$VETH_H" -o ens18 -s 10.99.0.0/30 -j ACCEPT 2>/dev/null
    iptables -D FORWARD -i ens18 -o "$VETH_H" -d 10.99.0.0/30 -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT 2>/dev/null
    ip netns del "$NS" 2>/dev/null
    ip link del "$VETH_H" 2>/dev/null
    exit 0
}
trap cleanup TERM INT EXIT

# --- namespace + veth -------------------------------------------------
ip netns del "$NS" 2>/dev/null
ip link del "$VETH_H" 2>/dev/null
ip netns add "$NS"
ip link add "$VETH_H" type veth peer name "$VETH_N"
ip addr add 10.99.0.1/30 dev "$VETH_H"
ip link set "$VETH_H" up
ip link set "$VETH_N" netns "$NS"
ip -n "$NS" addr add 10.99.0.2/30 dev "$VETH_N"
ip -n "$NS" link set "$VETH_N" up
ip -n "$NS" link set lo up
ip -n "$NS" route add default via 10.99.0.1

# --- host forwarding for the tunnel's own packets only ---------------
sysctl -qw net.ipv4.ip_forward=1
nft delete chain ip acrvpn forward 2>/dev/null
nft list table ip acrvpn >/dev/null 2>&1 || nft add table ip acrvpn
nft list chain ip acrvpn postrouting >/dev/null 2>&1 || \
    nft add chain ip acrvpn postrouting '{ type nat hook postrouting priority 100 ; }'
nft list ruleset | grep -q '10.99.0.0/30.*masquerade' || \
    nft add rule ip acrvpn postrouting oifname "ens18" ip saddr 10.99.0.0/30 masquerade
# The host FORWARD policy is DROP (mailcow-managed iptables). Without
# explicit accepts IN THAT CHAIN, the tunnel's own packets die at the
# veth — an nft base chain at an earlier priority does NOT rescue
# them: nft evaluates every base chain on the hook and the iptables
# chain's DROP still applies (learned live, 2026-12-03). So insert two
# scoped rules at the top of the iptables FORWARD chain; cleanup()
# removes them. Scoped to the veth subnet + uplink (ens18) only.
iptables -C FORWARD -i "$VETH_H" -o ens18 -s 10.99.0.0/30 -j ACCEPT 2>/dev/null || \
    iptables -I FORWARD 1 -i "$VETH_H" -o ens18 -s 10.99.0.0/30 -j ACCEPT
iptables -C FORWARD -i ens18 -o "$VETH_H" -d 10.99.0.0/30 -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT 2>/dev/null || \
    iptables -I FORWARD 2 -i ens18 -o "$VETH_H" -d 10.99.0.0/30 -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT

# DNS inside the namespace (queries egress via the tunnel once up;
# microsocks resolves through this too).
mkdir -p "/etc/netns/$NS"
printf 'nameserver 9.9.9.9\nnameserver 149.112.112.112\n' > "/etc/netns/$NS/resolv.conf"

# --- openvpn inside the namespace -------------------------------------
ip netns exec "$NS" openvpn --config "$CONF" --daemon --log /var/log/acreetionious-vpn-openvpn.log --writepid /run/acrvpn-openvpn.pid
# wait for tun0 (up to 90s; gateway round-robin may retry)
for i in $(seq 1 90); do
    if ip -n "$NS" link show tun0 >/dev/null 2>&1 && ip -n "$NS" addr show tun0 | grep -q 'inet '; then
        break
    fi
    sleep 1
done
if ! ip -n "$NS" addr show tun0 2>/dev/null | grep -q 'inet '; then
    echo "acreetionious-vpn: tun0 never came up; see /var/log/acreetionious-vpn-openvpn.log" >&2
    exit 1
fi
OVPN_PID=$(cat /run/acrvpn-openvpn.pid)

# --- SOCKS5 endpoint inside the namespace ------------------------------
ip netns exec "$NS" microsocks -i 10.99.0.2 -p 1080 >/var/log/acreetionious-vpn-microsocks.log 2>&1 &
SOCK_PID=$!
echo "acreetionious-vpn: tunnel up, SOCKS5 at 10.99.0.2:1080 (ns $NS, openvpn pid $OVPN_PID)"

# Supervise: if either child dies, exit so systemd restarts the stack.
while kill -0 "$OVPN_PID" 2>/dev/null && kill -0 "$SOCK_PID" 2>/dev/null; do
    sleep 5
done
echo "acreetionious-vpn: a child died (openvpn=$OVPN_PID microsocks=$SOCK_PID); exiting for restart" >&2
exit 1
