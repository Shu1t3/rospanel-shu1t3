#!/usr/bin/env bash
# Isolated installer checks. No systemd, network, package manager or root needed.
set -euo pipefail
source "$(dirname "$0")/install-tor.sh"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
file=$tmp/torrc
listener='LISTEN 0 128 127.0.0.1:9050 0.0.0.0:* users:(("tor",pid=123,fd=8))'
ss() { [[ -f $file ]] && echo "$listener" || true; }
apt-get() {
	echo "$*" >>"$tmp/apt"
	if [[ $* == *' tor' ]]; then echo '# defaults' >"$file"; fi
}
systemctl() { if [[ $1 == show ]]; then echo 123; else echo "$*" >>"$tmp/systemctl"; fi; }
tor() { client_config | cmp - "$file"; }
curl() {
	[[ $* == *'--proxy socks5h://127.0.0.1:9050 '* && $* == *'https://check.torproject.org/api/ip' ]] || return 1
	echo "{\"IsTor\":$is_tor}"
}
sleep() { :; }
is_tor=true
install_client "$file"
install_client "$file"
[[ $(grep -c ' tor$' "$tmp/apt") == 1 ]]
grep -qx 'enable --now tor.service' "$tmp/systemctl"
[[ $(grep -cx 'restart tor@default.service' "$tmp/systemctl") == 1 ]]
grep -qx 'start tor@default.service' "$tmp/systemctl"
grep -qx 'SocksPort 127.0.0.1:9050' "$file"
grep -qx 'ClientOnly 1' "$file"
grep -qx 'ControlPort 0' "$file"

reject() {
	if ("$@") 2>/dev/null; then echo "Unexpected success: $*" >&2; exit 1; fi
}
is_tor=false
reject check_tor
is_tor=true
listener=${listener/127.0.0.1/0.0.0.0}
reject check_tor
echo 'ORPort 9999' >"$file"
reject install_client "$file"
grep -qx 'ORPort 9999' "$file"
reject install_client "$tmp/other"
[[ $(grep -c ' tor$' "$tmp/apt") == 1 ]]
