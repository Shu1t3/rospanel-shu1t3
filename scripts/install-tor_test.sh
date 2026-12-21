#!/usr/bin/env bash
# Isolated installer checks. No systemd, network, package manager or root needed.
set -euo pipefail
source "$(dirname "$0")/install-tor.sh"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
file=$tmp/torrc
profile=$tmp/system_tor
override=$tmp/local/system_tor
listener='LISTEN 0 128 127.0.0.1:9050 0.0.0.0:* users:(("tor",pid=123,fd=8))'
ss() { if [[ -f $file ]]; then echo "$listener"; fi; }
apt-get() {
	echo "$*" >>"$tmp/apt"
	if [[ $* == *' tor' ]]; then echo '# defaults' >"$file"; fi
}
systemctl() { if [[ $1 == show ]]; then echo 123; else echo "$*" >>"$tmp/systemctl"; fi; }
tor() { [[ $1 == --verify-config && -f ${!#} && $valid == true ]]; }
curl() {
	[[ $* == *'--proxy socks5h://127.0.0.1:9050 '* && $* == *'https://check.torproject.org/api/ip' ]] || return 1
	echo "{\"IsTor\":$is_tor}"
}
sleep() { :; }
chown() { [[ $1 == root:debian-tor ]]; }
find_transport() { [[ -e "$tmp/pkg" ]] || return 1; transport=/usr/bin/webtunnel-client; }
install_webtunnel_package() { echo installed >>"$tmp/pkg"; }
apparmor_enabled() { return 0; }
apparmor_parser() { [[ $* == "-r $profile" && $parse == true ]]; }
valid=true
parse=true
is_tor=true

reject() {
	local code
	set +e
	(set -e; "$@") >"$tmp/stdout" 2>"$tmp/stderr"
	code=$?
	set -e
	if (( code == 0 )); then echo "Unexpected success: $1" >&2; exit 1; fi
}

(
	# A long-lived helper inheriting the installer lock prevents later runs.
	exec 9>>"$tmp/lock"
	systemctl() {
		if ( : >&9 ) 2>/dev/null; then die "installer lock leaked to systemctl"; fi
		if [[ $1 == show ]]; then echo 123; else echo "$*" >>"$tmp/systemctl"; fi
	}
	install_client "$file"
	: >&9
)
install_client "$file"
[[ $(grep -c ' tor$' "$tmp/apt") == 1 ]]
grep -qx 'enable --now tor.service' "$tmp/systemctl"
[[ $(grep -cx 'restart tor@default.service' "$tmp/systemctl") == 1 ]]
grep -qx 'start tor@default.service' "$tmp/systemctl"
client_config | cmp - "$file"

is_tor=false
reject check_tor
is_tor=true
original=$listener
listener=${listener/127.0.0.1/0.0.0.0}
reject check_tor
listener="${original%)},"'("other",pid=456,fd=9))'
reject check_tor
listener=$original
(
	systemctl() {
		if [[ -e $tmp/probed ]]; then echo 456; else touch "$tmp/probed"; echo 123; fi
	}
	reject check_tor
	grep -q 'restarted during exit verification' "$tmp/stderr"
)
echo 'ORPort 9999' >"$file"
reject install_client "$file"
grep -qx 'ORPort 9999' "$file"
reject install_client "$tmp/other"
[[ $(grep -c ' tor$' "$tmp/apt") == 1 ]]

# Input is data only. Errors do not expose the private path.
b='webtunnel [2001:db8::1]:443 0123456789ABCDEF0123456789ABCDEF01234567 url=https://example.com/qwer ver=0.0.7'
other='webtunnel 192.0.2.1:443 ABCDEF0123456789ABCDEF0123456789ABCDEF01 url=https://host.example.net:9443/test'
bridges=$(printf '%s\r\nBridge %s\n' "$b" "$other" | read_bridges --webtunnel)
[[ $bridges == "Bridge $b"$'\n'"Bridge $other" ]]
for bad in '' "$b"$'\nORPort 1' "${b/https/http}" "${b/example.com/x.local}" \
	"${b/example.com/127.0.0.1}" "${b/443/65536}" "${b/qwer/qwer;id}" "$b extra"; do
	reject read_bridges --webtunnel <<<"$bad"
	! grep -q qwer "$tmp/stderr" || exit 1
done
for _ in {1..17}; do echo "$b"; done >"$tmp/large"
reject read_bridges --webtunnel <"$tmp/large"

# Simulate a verified installed binary, without touching host /usr/bin.
verify_binary() { [[ $transport == /usr/bin/webtunnel-client ]]; }
echo '#include <local/system_tor>' >"$profile"
mkdir -p "$tmp/local"
echo '# local config' >"$override"
client_config >"$file"
parse=false
reject install_client "$file" "$bridges"
[[ $(cat "$override") == '# local config' ]]
parse=true
valid=false
reject install_client "$file" "$bridges"
client_config | cmp - "$file"
valid=true
is_tor=false
reject install_client "$file" "$bridges"
client_config | cmp - "$file"
[[ $(cat "$override") == '# local config' ]]

is_tor=true
install_client "$file" "$bridges"
grep -Fxq 'ClientTransportPlugin webtunnel exec /usr/bin/webtunnel-client' "$file"
[[ $(grep -c '^Bridge webtunnel ' "$file") == 2 ]]
cp "$file" "$tmp/expected"
install_client "$file"
install_client "$file" "$bridges"
cmp "$file" "$tmp/expected"
[[ $(grep -Fxc '/usr/bin/webtunnel-client rix,' "$override") == 1 ]]
[[ $(grep -c installed "$tmp/pkg") == 1 ]]
is_tor=false
reject install_client "$file" "Bridge $other"
cmp "$file" "$tmp/expected"
is_tor=true
install_client "$file" "Bridge $other"
[[ $(grep -c '^Bridge webtunnel ' "$file") == 1 ]]
echo 'Log notice stdout' >>"$file"
reject install_client "$file" "$bridges"
grep -q '^Log notice stdout' "$file"


# Suppress direct Tor startup while apt installs a fresh WebTunnel client.
rm "$file" "$tmp/pkg"
install_client "$file" "$bridges"
grep -Fxq 'mask --runtime tor@default.service' "$tmp/systemctl"
grep -Fxq 'unmask --runtime tor@default.service' "$tmp/systemctl"
cmp "$file" "$tmp/expected"

# Strict replacement changes only bridges, even if a stale panel offers it
# before the first installation or after a dependency has disappeared.
replacement=$(read_bridges --replace-bridges <<<"$other")
[[ $replacement == "Bridge $other" ]]
reject read_bridges --replace-bridges <<<"$b"$'\nORPort 1'
! grep -q qwer "$tmp/stderr" || exit 1
: >"$tmp/systemctl"
: >"$tmp/apt"
echo '# preserve this' >"$override"
reject install_client "$tmp/missing" "$replacement" 1
[[ ! -e $tmp/missing ]]
client_config >"$tmp/direct"
reject install_client "$tmp/direct" "$replacement" 1
client_config | cmp - "$tmp/direct"
echo 'ORPort 9999' >"$tmp/custom"
reject install_client "$tmp/custom" "$replacement" 1
grep -qx 'ORPort 9999' "$tmp/custom"
reject install_client "$file" '' 1
mv "$tmp/pkg" "$tmp/savedpkg"
reject install_client "$file" "$replacement" 1
[[ ! -e $tmp/pkg ]]
mv "$tmp/savedpkg" "$tmp/pkg"
(
	unset -f ss
	# Hide the host's ss while keeping the utilities used by existing_transport.
	mkdir "$tmp/path"
	for name in wc cmp awk sed tr cat; do ln -s "$(command -v "$name")" "$tmp/path/$name"; done
	PATH=$tmp/path
	reject install_client "$file" "$replacement" 1
)
grep -q 'Missing Tor or verification tools' "$tmp/stderr"
valid=false
reject install_client "$file" "$replacement" 1
valid=true
[[ ! -s $tmp/systemctl ]]
cmp "$file" "$tmp/expected"
is_tor=false
reject install_client "$file" "$replacement" 1
cmp "$file" "$tmp/expected"
[[ $(grep -cx 'restart tor@default.service' "$tmp/systemctl") == 2 ]]
is_tor=true
install_client "$file" "$replacement" 1
web_config /usr/bin/webtunnel-client "$replacement" | cmp - "$file"
install_client "$file" "$replacement" 1
[[ $(grep -cx 'restart tor@default.service' "$tmp/systemctl") == 3 ]]
[[ $(wc -l <"$tmp/systemctl") == 4 ]]
[[ $(cat "$override") == '# preserve this' && ! -s $tmp/apt ]]
[[ $(grep -c installed "$tmp/pkg") == 1 ]]
