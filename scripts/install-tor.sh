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

# Accept bridge data, never arbitrary torrc directives. Keep this grammar in
# sync with the API. Neither the command line nor errors contain bridge URLs.
valid_port() {
	[[ $1 =~ ^[0-9]{1,5}$ ]] && (( 10#$1 >= 1 && 10#$1 <= 65535 ))
}

bridge_config() {
	local LC_ALL=C line count=0 address fingerprint url version host label
	local -a fields labels
	local endpoint='^(([0-9]{1,3}\.){3}[0-9]{1,3}|\[[0-9A-Fa-f:]+\]):([0-9]{1,5})$'
	local target='^url=https://(([a-zA-Z0-9][a-zA-Z0-9-]*\.)+[a-zA-Z][a-zA-Z0-9-]*)(:([0-9]{1,5}))?/[a-zA-Z0-9._~+%/-]+$'
	while IFS= read -r line || [[ -n $line ]]; do
		line=${line%$'\r'}
		[[ $line != *$'\r'* ]] || return 1
		IFS=$' \t' read -ra fields <<<"$line"
		(( ${#fields[@]} > 0 )) || continue
		if [[ ${fields[0]} == Bridge ]]; then fields=("${fields[@]:1}"); fi
		(( ++count <= 16 && (${#fields[@]} == 4 || ${#fields[@]} == 5) )) || return 1
		line="${fields[*]}"
		[[ ${fields[0]} == webtunnel && ${#line} -le 2048 ]] || return 1
		address=${fields[1]} fingerprint=${fields[2]} url=${fields[3]} version=${fields[4]:-}
		[[ $address =~ $endpoint ]] && valid_port "${BASH_REMATCH[3]}" || return 1
		[[ $fingerprint =~ ^[a-fA-F0-9]{40}$ && $url =~ $target ]] || return 1
		host=$(tr '[:upper:]' '[:lower:]' <<<"${BASH_REMATCH[1]}")
		(( ${#host} <= 253 )) || return 1
		IFS=. read -ra labels <<<"$host"
		for label in "${labels[@]}"; do (( ${#label} <= 63 )) || return 1; done
		case "$host" in *-.*|*-|*.local|*.localhost|*.internal|home.arpa|*.home.arpa) return 1 ;; esac
		[[ -z ${BASH_REMATCH[4]} ]] || valid_port "${BASH_REMATCH[4]}" || return 1
		[[ -z $version || $version =~ ^ver=[0-9]+\.[0-9]+\.[0-9]+$ ]] || return 1
		printf 'Bridge %s\n' "$line"
	done
	(( count > 0 ))
}

read_bridges() {
	local LC_ALL=C input='' line
	if [[ $1 == --webtunnel-tty || $1 == --replace-bridges-tty ]]; then
		echo 'Paste WebTunnel bridges, one per line. End with a blank line.' >&2
		while IFS= read -rs line </dev/tty; do
			echo >&2
			[[ -n $line ]] || break
			input+="$line"$'\n'
			(( ${#input} <= 32768 )) || die "Too many bridge bytes"
		done
	elif IFS= read -rd '' -n 32769 input; then
		die "Too many bridge bytes or embedded NUL"
	fi
	bridge_config <<<"$input" || die "Invalid WebTunnel bridges (1-16 lines)"
}

web_config() {
	client_config | sed '1d'
	printf 'UseBridges 1\nClientTransportPlugin webtunnel exec %s\n%s\n' "$1" "$2"
}

# Recognize only the exact layouts we write, including the original manual
# WebTunnel recipe. Never execute a path obtained from arbitrary torrc data.
existing_transport() {
	local path=$1 binary bridges
	[[ -f $path && ! -L $path && $(wc -c <"$path") -le 34000 ]] || return 1
	if client_config | cmp -s - "$path"; then return 0; fi
	binary=$(awk 'NR == 6 {print $4}' "$path")
	[[ $binary == /usr/bin/webtunnel-client || $binary == /usr/bin/lyrebird ]] || return 1
	bridges=$(sed '1,6d' "$path" | bridge_config) || return 1
	web_config "$binary" "$bridges" | cmp -s - "$path" || return 1
	printf '%s' "$binary"
}

apt_refresh() {
	if [[ -z $updated ]]; then
		apt-get update
		updated=1
	fi
}

# Prefer the administrator's repositories. On e.g. Debian 13 the stock suite
# lacks both transports. Limit the Tor archive to a single APT invocation,
# with separate indexes and a pinned signing key. Never change host sources.
install_webtunnel_package() (
	set -euo pipefail
	umask 022
	local package suite key
	local -a packages=(webtunnel lyrebird)
	case ${1:-} in
		/usr/bin/lyrebird) packages=(lyrebird) ;;
		/usr/bin/webtunnel-client) packages=(webtunnel) ;;
		'') ;;
		*) return 1 ;;
	esac
	for package in "${packages[@]}"; do
		if LC_ALL=C apt-cache policy "$package" | grep -E 'Candidate: [0-9]' >/dev/null; then
			apt-get install -y --no-install-recommends "$package" </dev/null
			return
		fi
	done

	suite=$(. /etc/os-release; printf '%s' "${VERSION_CODENAME:-}")
	case "$suite" in
		bookworm|trixie|forky|jammy|noble|resolute) ;;
		*) echo "No transport package for this suite. Install webtunnel or lyrebird first." >&2; return 1 ;;
	esac
	work=$(mktemp -d /var/tmp/rospanel-apt.XXXXXXXX)
	trap 'rm -rf -- "$work"' EXIT
	chmod 755 "$work"
	mkdir "$work/lists"
	key=$work/tor.asc
	curl -q -fsSL --proto '=https' --max-time 30 \
		https://deb.torproject.org/torproject.org/A3C4F0F979CAA22CDBA8F512EE8CBC9E886DDD89.asc -o "$key"
	echo "3a17ae045c544aecc065cf401a4ed96dfc99b6081c8b8989716772773c4f2d1d  $key" | sha256sum -c -
	printf 'deb [signed-by=%s] https://deb.torproject.org/torproject.org %s main\n' "$key" "$suite" >"$work/tor.list"
	local -a opts=(-o "Dir::Etc::sourcelist=$work/tor.list" -o 'Dir::Etc::sourceparts=-'
		-o "Dir::State::lists=$work/lists" -o APT::Get::List-Cleanup=0)
	apt-get "${opts[@]}" update </dev/null
	apt-get "${opts[@]}" install -y --no-install-recommends --no-remove "${packages[0]}" </dev/null
)

find_transport() {
	if [[ -n $transport ]]; then
		[[ -x $transport ]]
	elif [[ -x /usr/bin/webtunnel-client ]]; then
		transport=/usr/bin/webtunnel-client
	elif [[ -x /usr/bin/lyrebird ]]; then
		transport=/usr/bin/lyrebird
	else
		return 1
	fi
}

install_transport() {
	if ! find_transport; then
		apt_refresh
		install_webtunnel_package "$transport"
		find_transport || die "WebTunnel client missing after installation"
	fi
	verify_binary
}

verify_binary() {
	[[ -f $transport && ! -L $transport &&
		$(stat -c %u "$transport") == 0 && $(stat -c %a "$transport") =~ ^[57][0154][0154]$ ]] ||
		die "Expected a root-owned WebTunnel client in /usr/bin"
}

profile=/etc/apparmor.d/system_tor
override=/etc/apparmor.d/local/system_tor
apparmor_enabled() {
	# A minimal Debian guest can have kernel support and the packaged
	# profile on disk but no userspace parser or loaded Tor policy.
	[[ -f /sys/module/apparmor/parameters/enabled ]] &&
		grep -q '^Y' /sys/module/apparmor/parameters/enabled || return 1
	if ! command -v apparmor_parser >/dev/null; then
		local profiles=/sys/kernel/security/apparmor/profiles
		if [[ -r $profiles ]] && grep -q '^system_tor ' "$profiles"; then
			die "Active system_tor profile requires apparmor_parser"
		fi
		return 1
	fi
}

# tor@default runs under system_tor, unlike a standalone test instance.
# Only allow the selected packaged helper to inherit that same profile.
configure_apparmor() {
	local rule="$transport rix,"
	[[ -f $profile ]] && apparmor_enabled || return 0
	if grep -Eq "^[[:space:]]*${transport}[[:space:]]+rix," "$profile"; then return 0; fi
	grep -Eq '^[[:space:]]*#?include([[:space:]]+if[[:space:]]+exists)?[[:space:]]+<local/system_tor>' "$profile" ||
		die "Check system_tor AppArmor profile for the local/system_tor include"
	[[ ! -L $override ]] || die "Refusing AppArmor override symlink"
	if [[ -e $override ]]; then
		[[ -f $override ]] || die "Expected a regular AppArmor override"
		if grep -Fxq "$rule" "$override"; then return 0; fi
		cp -p "$override" "$transaction/profile"
	fi
	mkdir -p "${override%/*}"
	profile_changed=1
	printf '\n%s\n' "$rule" >>"$override"
	apparmor_parser -r "$profile"
}

listeners() { ss -H -ltnp 'sport = :9050'; }

check_listener() {
	local pid=$1 sockets
	sockets=$(listeners)
	[[ $pid =~ ^[1-9][0-9]*$ && $sockets != *$'\n'* &&
		$sockets != *pid=*pid=* &&
		$sockets == *"pid=$pid,"* && $(awk '{print $4}' <<<"$sockets") == 127.0.0.1:9050 ]] ||
		die "Expected only tor@default listening on 127.0.0.1:9050"
}

check_tor() {
	local pid attempt
	pid=$(systemctl show -p MainPID --value tor@default.service)
	check_listener "$pid"
	for attempt in {1..6}; do
		if curl -q -fsS --noproxy '' --proxy socks5h://127.0.0.1:9050 --max-time 20 \
			https://check.torproject.org/api/ip | jq -e '.IsTor == true' >/dev/null; then
			# Bootstrap can take minutes. Never certify a replacement service
			# or a socket shared with another process during the check.
			[[ $(systemctl show -p MainPID --value tor@default.service) == "$pid" ]] ||
				die "Tor restarted during exit verification. Retry --check"
			check_listener "$pid"
			echo "Tor client ready (IsTor=true)"
			return
		fi
		if (( attempt < 6 )); then sleep 5; fi
	done
	die "Tor exit not confirmed. Inspect journalctl -u tor@default.service, then retry --check"
}

finish_install() {
	local status=$?
	trap - EXIT
	if [[ -n $masked ]]; then systemctl unmask --runtime tor@default.service || echo "Check tor@default runtime mask" >&2; fi
	if (( status != 0 )); then
		if [[ -n $profile_changed ]]; then
			if [[ -f $transaction/profile ]]; then cp -p "$transaction/profile" "$override"; else rm -f "$override"; fi
			apparmor_parser -r "$profile" || echo "Check AppArmor profile" >&2
		fi
		if [[ -n $restore ]]; then
			mv -f "$transaction/original" "$config"
			echo "Previous Tor configuration restored" >&2
			systemctl restart tor@default.service || echo "Check tor@default.service" >&2
		fi
	fi
	if [[ -n $transaction ]]; then rm -rf "$transaction"; fi
	exit "$status"
}

install_client() (
	# The parent shell owns the flock until this subshell exits. A helper
	# that survives setup must not keep the next bridge replacement locked.
	exec 9>&-
	# Keep EXIT state in this private subshell. Bash can unwind function
	# locals before invoking the trap when a nested command fails under -e.
	config=$1
	local bridges=${2:-} replace_only=${3:-} transport='' updated='' fresh='' action=start
	transaction='' profile_changed='' restore='' masked=''
	umask 022
	[[ ! -L $config ]] || die "Refusing symlink $config"
	if [[ -e $config ]]; then
		transport=$(existing_transport "$config") || die "Existing $config left untouched. Configure Tor manually"
	else
		fresh=1
	fi
	if [[ -n $replace_only ]]; then
		# Recheck under the install lock. The node's mode or dependencies may
		# have changed since the panel offered the replacement.
		[[ -n $transport && -n $bridges ]] || die "Expected an existing managed WebTunnel configuration and a new bridge list"
		find_transport || die "Configured WebTunnel client missing. Run the full installer"
		verify_binary
	fi
	if [[ -n $fresh ]] || ! command -v jq >/dev/null || ! command -v ss >/dev/null ||
		! command -v curl >/dev/null || ! command -v tor >/dev/null; then
		[[ -z $replace_only ]] || die "Missing Tor or verification tools. Run the full installer"
		apt_refresh
		apt-get install -y --no-install-recommends iproute2 ca-certificates curl jq procps
	fi
	if [[ -n $fresh ]]; then
		local sockets
		sockets=$(listeners)
		[[ -z $sockets ]] || die "TCP port 9050 already in use"
	fi
	if [[ -z $replace_only && ( -n $bridges || -n $transport ) ]]; then install_transport; fi
	trap finish_install EXIT
	trap 'exit 130' INT TERM HUP
	if [[ -n $fresh ]]; then
		# The distro may start tor@default while installing the package.
		# Never try direct connections before applying requested bridges.
		if [[ -n $bridges ]]; then
			if [[ -e /run/systemd/system/tor@default.service || -L /run/systemd/system/tor@default.service ]]; then
				die "Check existing tor@default runtime unit"
			fi
			systemctl mask --runtime tor@default.service
			masked=1
		fi
		apt-get install -y --no-install-recommends tor
		[[ -f $config && ! -L $config ]] || die "Expected a package torrc"
		awk '/^[[:space:]]*($|#)/ {next} {exit 1}' "$config" || die "Unexpected directives in $config"
	fi

	umask 077
	transaction=$(mktemp -d "${config%/*}/.rospanel.XXXXXX")
	if [[ -n $bridges ]]; then
		web_config "$transport" "$bridges" >"$transaction/new"
	elif [[ -n $fresh ]]; then
		client_config >"$transaction/new"
	fi
	if [[ -f $transaction/new ]] && ! cmp -s "$transaction/new" "$config"; then
		verify_config "$transaction/new"
		chown root:debian-tor "$transaction/new"
		chmod 640 "$transaction/new"
		if [[ -z $fresh ]]; then
			cp -p "$config" "$transaction/original"
			restore=1
		fi
		mv -f "$transaction/new" "$config"
		action=restart
	else
		verify_config "$config"
	fi
	if [[ -z $replace_only && -n $transport ]]; then configure_apparmor; fi
	if [[ -n $masked ]]; then
		systemctl unmask --runtime tor@default.service
		masked=''
	fi
	# tor.service is the autostart target. tor@default may already be running
	# with the package defaults immediately after apt-get install.
	if [[ -z $replace_only ]]; then systemctl enable --now tor.service; fi
	systemctl "$action" tor@default.service
	check_tor
)

verify_config() {
	# Avoid printing validation errors which can contain complete bridge URLs.
	tor --verify-config --defaults-torrc /usr/share/tor/tor-service-defaults-torrc -f "$1" >/dev/null 2>&1 ||
		die "Tor rejected the configuration. Verify the bridge format"
}

if [[ ${BASH_SOURCE[0]:-$0} == "$0" ]]; then
	(( EUID == 0 )) || die "Run as root"
	[[ -d /run/systemd/system && -x /usr/bin/apt-get ]] || die "Requires Debian/Ubuntu and systemd"
	bridges='' replace_only=''
	case "$*" in
		'') ;;
		--check) check_tor; exit 0 ;;
		--webtunnel|--webtunnel-tty) bridges=$(read_bridges "$1") ;;
		--replace-bridges|--replace-bridges-tty) replace_only=1; bridges=$(read_bridges "$1") ;;
		*) die "Usage: sudo bash scripts/install-tor.sh [--check | --webtunnel < bridges.txt | --webtunnel-tty | --replace-bridges < bridges.txt | --replace-bridges-tty]" ;;
	esac
	exec 9>>/run/rospanel-install-tor.lock
	flock -n 9 || die "Tor installation already in progress"
	# A restricted panel may not read the CLI process's /proc/PID/fd.
	# Readers use this hint only while the kernel confirms a live lock.
	printf '%s\n' "$BASHPID" >/run/rospanel-install-tor.lock
	install_client /etc/tor/torrc "$bridges" "$replace_only" </dev/null
fi
