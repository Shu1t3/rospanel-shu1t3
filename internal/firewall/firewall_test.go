package firewall

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestIsDisabled(t *testing.T) {
	for _, v := range []string{"off", "OFF", " 0 ", "false", "no", "disable", "disabled"} {
		t.Setenv("ROSPANEL_FIREWALL", v)
		if !IsDisabled() {
			t.Fatalf("disabled flag %q ignored", v)
		}
		if err := SetupUFW(t.Context()); err != nil {
			t.Fatalf("opt out %q: %v", v, err)
		}
	}
	for _, v := range []string{"", "1", "on", "true"} {
		t.Setenv("ROSPANEL_FIREWALL", v)
		if IsDisabled() {
			t.Fatalf("unexpected opt out %q", v)
		}
	}
}

func TestSetupUFW(t *testing.T) {
	for _, tc := range []struct {
		name, status, added, tool, rule, failed string
		wantEnable, wantErr                     bool
	}{
		{name: "clean", wantEnable: true},
		{name: "active", status: "Status: active\nRules"},
		{name: "unrecognized", status: "unknown", wantErr: true},
		{name: "cannot check status", failed: "ufw status", wantErr: true},
		{name: "user rules", added: "Added user rules:\nufw deny 22/tcp"},
		{name: "existing nft", tool: "nft", rule: "table inet custom {}"},
		{name: "existing iptables", tool: "iptables-save", rule: ":INPUT DROP [0:0]"},
		{name: "existing ip6tables", tool: "ip6tables-save", rule: "-A INPUT -j REJECT"},
		{name: "existing legacy", tool: "iptables-legacy-save", rule: ":CUSTOM - [0:0]"},
		{name: "firewalld", tool: "firewall-cmd"},
		{name: "cannot inspect ssh", failed: "sshd -T", wantErr: true},
		{name: "cannot inspect rules", failed: "ufw show added", wantErr: true},
		{name: "cannot allow SSH", failed: "ufw allow 2202/tcp", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SSH_CONNECTION", "192.0.2.1 50344 192.0.2.2 2201")
			t.Setenv("SSH_CLIENT", "192.0.2.1 50344 2202")
			var writes []string
			has := func(tool string) bool { return tool == "sshd" || tool == "ufw" || tool == tc.tool }
			err := setup(has, func(name string, args ...string) (string, error) {
				call := strings.Join(append([]string{name}, args...), " ")
				if call == tc.failed {
					return "", errors.New("fixture failure")
				}
				if name == tc.tool {
					return tc.rule, nil
				}
				switch name {
				case "sshd":
					return "port 22\nport 2201", nil
				case "ss":
					return "LISTEN 0 128 [::]:2203 [::]:* users:((\"sshd\",pid=10,fd=3))\nLISTEN 0 128 *:80 *:* users:((\"httpd\",pid=11,fd=4))", nil
				case "systemctl":
					return "[::]:2204 ssh.socket ssh.service", nil
				case "ufw":
					switch call {
					case "ufw status":
						if tc.status != "" {
							return tc.status, nil
						}
						return "Status: inactive", nil
					case "ufw show added":
						return tc.added, nil
					default:
						writes = append(writes, call)
						return "", nil
					}
				}
				t.Fatal(call)
				return "", nil
			})
			if (err != nil) != tc.wantErr {
				t.Fatalf("unexpected error: %v", err)
			}
			want := []string{"ufw allow 22/tcp", "ufw allow 2201/tcp", "ufw allow 2202/tcp", "ufw allow 2203/tcp", "ufw allow 2204/tcp", "ufw --force enable"}
			if tc.wantEnable && !slices.Equal(writes, want) {
				t.Fatalf("setup: %v", writes)
			}
			if !tc.wantEnable && slices.Contains(writes, "ufw --force enable") {
				t.Fatal("enabled UFW")
			}
			if !tc.wantEnable && !tc.wantErr && len(writes) > 0 {
				t.Fatalf("unexpected writes: %v", writes)
			}
		})
	}
}

func TestSetupUFWInstallAndMissingSSH(t *testing.T) {
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("SSH_CLIENT", "")
	var calls []string
	err := setup(func(name string) bool { return name == "apt-get" }, func(name string, args ...string) (string, error) {
		call := strings.Join(append([]string{name}, args...), " ")
		calls = append(calls, call)
		if call == "ufw status" {
			return "Status: inactive", nil
		}
		return "", nil
	})
	if err == nil || !strings.Contains(err.Error(), "SSH ports") || len(calls) < 2 || calls[0] != "apt-get update -qq" || calls[1] != "apt-get install --no-remove -y -qq ufw" || slices.Contains(calls, "ufw --force enable") {
		t.Fatalf("got %v, %v", calls, err)
	}
}
