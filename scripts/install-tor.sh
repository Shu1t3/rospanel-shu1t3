#!/usr/bin/env bash
# Optional, on the Xray host only. Use the distro's tor@default systemd instance.
set -euo pipefail

die() { echo "error: $*" >&2; exit 1; }

client_config() {
	cat <<'TOR'
# RosPanel Tor client
ClientOnly 1
SocksPort 127.0.0.1:9050
ControlPort 0
ORPort 0
TOR
}

listeners() { ss -H -ltnp 'sport = :9050'; }

check_tor() {
	local sockets pid attempt
	pid=$(systemctl show -p MainPID --value tor@default.service)
	sockets=$(listeners)
	[[ $pid =~ ^[1-9][0-9]*$ && $sockets != *$'\n'* &&
		$sockets == *"pid=$pid,"* && $(awk '{print $4}' <<<"$sockets") == 127.0.0.1:9050 ]] ||
		die "Expected only tor@default listening on 127.0.0.1:9050"
	for attempt in {1..6}; do
		if curl -q -fsS --noproxy '' --proxy socks5h://127.0.0.1:9050 --max-time 20 \
			https://check.torproject.org/api/ip | jq -e '.IsTor == true' >/dev/null; then
			echo "Tor client ready (IsTor=true)"
			return
		fi
		if (( attempt < 6 )); then sleep 5; fi
	done
	die "Tor exit not confirmed. Inspect journalctl -u tor@default.service, then retry --check"
}

install_client() {
	local config=$1 sockets action=start
	[[ ! -L $config ]] || die "Refusing symlink $config"
	if [[ -e $config ]]; then
		client_config | cmp -s - "$config" || die "Existing $config left untouched. Configure Tor manually"
	else
		apt-get update
		apt-get install -y --no-install-recommends iproute2 ca-certificates curl jq procps
		sockets=$(listeners)
		[[ -z $sockets ]] || die "TCP port 9050 already in use"
		apt-get install -y --no-install-recommends tor
		# Never replace a vendor or administrator configuration with active directives.
		[[ -f $config && ! -L $config ]] || die "Expected a package torrc"
		awk '/^[[:space:]]*($|#)/ {next} {exit 1}' "$config" || die "Unexpected directives in $config"
		client_config > "$config"
		action=restart
	fi
	tor --verify-config --defaults-torrc /usr/share/tor/tor-service-defaults-torrc -f "$config"
	# tor.service is the autostart target. tor@default may already be running
	# with the package defaults immediately after apt-get install.
	systemctl enable --now tor.service
	systemctl "$action" tor@default.service
	check_tor
}

if [[ ${BASH_SOURCE[0]:-$0} == "$0" ]]; then
	(( EUID == 0 )) || die "Run as root"
	[[ -d /run/systemd/system && -x /usr/bin/apt-get ]] || die "Requires Debian/Ubuntu and systemd"
	case "$*" in
		'') install_client /etc/tor/torrc </dev/null ;;
		--check) check_tor ;;
		*) die "Usage: sudo bash scripts/install-tor.sh [--check]" ;;
	esac
fi
