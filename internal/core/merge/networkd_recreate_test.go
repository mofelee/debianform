package merge

import (
	"slices"
	"strings"
	"testing"
)

func compileNetworkdActivation(t *testing.T, block, body string) ([]string, error) {
	t.Helper()
	program, err := parseOrCompileInline(t, `
host "router" {
  systemd {
    networkd {
      `+block+` "test" {
`+body+`
      }
    }
  }
}
`)
	if err != nil {
		return nil, err
	}
	return program.Hosts[0].Systemd.Networkd.NetDevs["test"].Activation.Recreate, nil
}

func TestCompileNetworkdRecreateAcceptsOwnedLinks(t *testing.T) {
	tests := []struct {
		name string
		body string
		want []string
	}{
		{name: "compatibility", body: `netdev = {
  Name = "wg0"
  Kind = "wireguard"
}
activation {
  recreate = ["wg0"]
}`, want: []string{"wg0"}},
		{name: "veth peer", body: `section "netdev" {
  name = "NetDev"
  settings = {
    Name = "veth0"
    Kind = "veth"
  }
}
section "peer" {
  name     = "Peer"
  settings = { Name = "veth1" }
}
activation {
  recreate = ["veth0", "veth1"]
}`, want: []string{"veth0", "veth1"}},
		{name: "independent tunnel", body: `content = "[NetDev]\nName=gre1\nKind=gre\n\n[Tunnel]\nIndependent=yes\n"
activation {
  recreate = ["gre1"]
}`, want: []string{"gre1"}},
		{name: "absent", body: `ensure = "absent"
activation {
  recreate = ["wg0"]
}`, want: []string{"wg0"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := compileNetworkdActivation(t, "netdev", tt.body)
			if err != nil || !slices.Equal(got, tt.want) {
				t.Fatalf("recreate = %q, error = %v, want %q", got, err, tt.want)
			}
		})
	}
}

func TestCompileRejectsInvalidNetworkdRecreate(t *testing.T) {
	netdev := func(name, kind, recreate string) string {
		return "content = \"[NetDev]\\nName=" + name + "\\nKind=" + kind + "\\n\"\nactivation {\n  recreate = " + recreate + "\n}"
	}
	tests := []struct {
		name  string
		block string
		body  string
		want  string
	}{
		{name: "unrelated link", body: netdev("wg0", "wireguard", `["wg0", "eth0"]`), want: `entry "eth0" is not created by this netdev, which owns wg0`},
		{name: "duplicate", body: netdev("wg0", "wireguard", `["wg0", "wg0"]`), want: "duplicate"},
		{name: "invalid name", body: netdev("../wg0", "wireguard", `["../wg0"]`), want: "is not a valid interface name"},
		{name: "vlan", body: netdev("vlan5", "vlan", `["vlan5"]`), want: `does not support kind "vlan"`},
		{name: "dependent tunnel", body: netdev("vx0", "vxlan", `["vx0"]`), want: `does not support kind "vxlan"`},
		{name: "empty", body: netdev("wg0", "wireguard", `[]`), want: "requires recreate, reconfigure, or post_reload"},
		{name: "network", block: "network", body: "content = \"[Match]\\nName=wg0\\n\"\nactivation {\n  recreate = [\"wg0\"]\n}", want: "supported only on netdev resources"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			block := tt.block
			if block == "" {
				block = "netdev"
			}
			_, err := compileNetworkdActivation(t, block, tt.body)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
		})
	}
}
