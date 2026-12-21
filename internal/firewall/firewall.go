// Package firewall implements the optional installation-time UFW setup.
// Runtime listener rules belong to hostfw.
package firewall

import (
	"context"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

func IsDisabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("ROSPANEL_FIREWALL"))) {
	case "off", "false", "0", "no", "disable", "disabled":
		return true
	}
	return false
}

// SetupUFW is called only by install --setup-ufw, never on service startup.
func SetupUFW(ctx context.Context) error {
	if IsDisabled() {
		log.Print("install: UFW setup disabled by ROSPANEL_FIREWALL")
		return nil
	}
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return fmt.Errorf("UFW setup requires root on Linux")
	}
	return setup(func(name string) bool { _, err := exec.LookPath(name); return err == nil },
		func(name string, args ...string) (string, error) {
			cmd := exec.CommandContext(ctx, name, args...)
			cmd.Env = append(os.Environ(), "LC_ALL=C", "DEBIAN_FRONTEND=noninteractive")
			out, err := cmd.CombinedOutput()
			if err != nil {
				return "", fmt.Errorf("%s %s: %w (%s)", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
			}
			return strings.TrimSpace(string(out)), nil
		})
}

type command func(string, ...string) (string, error)

func setup(has func(string) bool, run command) error {
	// Avoid installing competing firewall packages or flushing an operator's chains.
	if has("firewall-cmd") {
		log.Print("install: firewalld present, leaving firewall unchanged")
		return nil
	}
	if has("nft") {
		rules, err := run("nft", "list", "ruleset")
		if err != nil {
			return err
		}
		if rules != "" {
			log.Print("install: existing nftables rules, leaving firewall unchanged")
			return nil
		}
	}
	for _, tool := range []string{"iptables-save", "ip6tables-save", "iptables-legacy-save", "ip6tables-legacy-save"} {
		if !has(tool) {
			continue
		}
		rules, err := run(tool)
		if err != nil {
			return err
		}
		for line := range strings.SplitSeq(rules, "\n") {
			if strings.HasPrefix(line, "-") || strings.HasPrefix(line, ":") && !strings.Contains(line, " ACCEPT ") {
				log.Print("install: existing iptables policy, leaving firewall unchanged")
				return nil
			}
		}
	}
	if !has("ufw") {
		if err := installUFW(has, run); err != nil {
			return err
		}
	}
	status, err := run("ufw", "status")
	if err != nil {
		return err
	}
	if strings.HasPrefix(status, "Status: active") {
		log.Print("install: UFW already active, leaving it unchanged")
		return nil
	}
	if status != "Status: inactive" {
		return fmt.Errorf("could not confirm inactive UFW")
	}
	added, err := run("ufw", "show", "added")
	if err != nil {
		return err
	}
	for line := range strings.SplitSeq(added, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "ufw ") {
			log.Print("install: existing UFW rules, leaving them unchanged")
			return nil
		}
	}
	// Preserve the host's default policies. Do not enable until every SSH
	// listener is accounted for and all allow commands have succeeded.
	ports, err := sshPorts(has, run)
	if err != nil {
		return err
	}
	for _, port := range ports {
		if _, err := run("ufw", "allow", fmt.Sprintf("%d/tcp", port)); err != nil {
			return err
		}
	}
	_, err = run("ufw", "--force", "enable")
	return err
}

func installUFW(has func(string) bool, run command) error {
	var err error
	switch {
	case has("apt-get"):
		if _, err = run("apt-get", "update", "-qq"); err != nil {
			return err
		}
		_, err = run("apt-get", "install", "--no-remove", "-y", "-qq", "ufw")
	case has("dnf"):
		_, err = run("dnf", "install", "-y", "-q", "ufw")
	case has("yum"):
		_, err = run("yum", "install", "-y", "-q", "ufw")
	case has("pacman"):
		_, err = run("pacman", "-S", "--noconfirm", "ufw")
	case has("apk"):
		_, err = run("apk", "add", "ufw")
	default:
		return fmt.Errorf("no supported package manager for UFW")
	}
	return err
}

// Include the current session, effective configuration (including drop-ins),
// running listeners and systemd socket activation. Never guess port 22.
func sshPorts(has func(string) bool, run command) ([]int, error) {
	var ports []int
	add := func(raw string) error {
		p, err := strconv.Atoi(raw)
		if err != nil || p < 1 || p > 65535 {
			return fmt.Errorf("invalid SSH port %q", raw)
		}
		ports = append(ports, p)
		return nil
	}
	for key, n := range map[string]int{"SSH_CLIENT": 3, "SSH_CONNECTION": 4} {
		if fields := strings.Fields(os.Getenv(key)); len(fields) > 0 {
			if len(fields) != n {
				return nil, fmt.Errorf("invalid %s", key)
			}
			if err := add(fields[n-1]); err != nil {
				return nil, err
			}
		}
	}
	if has("sshd") {
		config, err := run("sshd", "-T")
		if err != nil {
			return nil, err
		}
		for line := range strings.SplitSeq(config, "\n") {
			if value, ok := strings.CutPrefix(line, "port "); ok {
				if err := add(value); err != nil {
					return nil, err
				}
			}
		}
	}
	listeners, err := run("ss", "-H", "-ltnp")
	if err != nil {
		return nil, err
	}
	for line := range strings.SplitSeq(listeners, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 || (!strings.Contains(line, `"sshd"`) && !strings.Contains(line, `"dropbear"`)) {
			continue
		}
		_, port, err := net.SplitHostPort(fields[3])
		if err != nil {
			return nil, err
		}
		if err := add(port); err != nil {
			return nil, err
		}
	}
	sockets, err := run("systemctl", "list-sockets", "--no-legend", "--no-pager", "--full", "ssh.socket", "sshd.socket")
	if err != nil {
		return nil, err
	}
	for line := range strings.SplitSeq(sockets, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		_, port, err := net.SplitHostPort(fields[0])
		if err != nil {
			return nil, err
		}
		if err := add(port); err != nil {
			return nil, err
		}
	}
	if len(ports) == 0 {
		return nil, fmt.Errorf("cannot identify SSH ports, refusing to enable UFW")
	}
	slices.Sort(ports)
	return slices.Compact(ports), nil
}
