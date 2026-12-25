package graph

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// networkdSandbox runs activation scripts against fake commands. PATH holds
// nothing else, so a script can never reach the links of the test machine.
type networkdSandbox struct {
	t   *testing.T
	dir string
}

func newNetworkdSandbox(t *testing.T, links ...string) networkdSandbox {
	t.Helper()
	sandbox := networkdSandbox{t: t, dir: t.TempDir()}
	for _, dir := range []string{"bin", "links"} {
		if err := os.Mkdir(filepath.Join(sandbox.dir, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, link := range links {
		sandbox.write("links/"+link, "")
	}
	log := "echo \"${0##*/} $*\" >> \"$SANDBOX/calls\"\n"
	sandbox.command("systemctl", log)
	sandbox.command("sleep", log)
	sandbox.command("networkctl", log+"for link in $RECREATED; do : > \"$SANDBOX/links/$link\"; done\n")
	// The interface index is far above any real one, so no state file exists.
	sandbox.command("ip", `[ "$1" = -o ] && shift
name="$4"
[ "$3" = dev ] || name="$3"
case "$2" in
show)
  [ -e "$SANDBOX/links/$name" ] || exit 1
  echo "2000000001: $name: <NOARP>"
  ;;
delete)
  echo "ip $*" >> "$SANDBOX/calls"
  [ "$name" != "$UNDELETABLE" ] || exit 2
  /bin/rm "$SANDBOX/links/$name"
  ;;
esac
`)
	return sandbox
}

func (s networkdSandbox) write(name, content string) {
	s.t.Helper()
	if err := os.WriteFile(filepath.Join(s.dir, name), []byte(content), 0o755); err != nil {
		s.t.Fatal(err)
	}
}

func (s networkdSandbox) command(name, body string) {
	s.write("bin/"+name, "#!/bin/sh\n"+body)
}

func (s networkdSandbox) run(script string, env ...string) (calls []string, output string, err error) {
	s.t.Helper()
	command := exec.Command("/bin/sh", "-s")
	command.Stdin = strings.NewReader(script)
	command.Env = append([]string{"PATH=" + filepath.Join(s.dir, "bin"), "SANDBOX=" + s.dir}, env...)
	combined, err := command.CombinedOutput()
	data, readErr := os.ReadFile(filepath.Join(s.dir, "calls"))
	if readErr != nil && !os.IsNotExist(readErr) {
		s.t.Fatal(readErr)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n"), string(combined), err
}

func TestNetworkdRecreateCommandDeletesExistingLinksBeforeOneReload(t *testing.T) {
	sandbox := newNetworkdSandbox(t, "wg0", "old0")
	calls, output, err := sandbox.run(networkdRecreateCommand([]string{"wg0", "wg1"}, []string{"old0", "wg0"}))
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	want := []string{
		"systemctl start systemd-networkd.service",
		"ip link delete dev wg0",
		"networkctl reload",
		"ip link delete old0",
	}
	if strings.Join(calls, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls = %q, want %q", calls, want)
	}
}

func TestNetworkdRecreateCommandReloadsAfterFailedDelete(t *testing.T) {
	sandbox := newNetworkdSandbox(t, "wg0", "wg1")
	calls, output, err := sandbox.run(networkdRecreateCommand([]string{"wg0", "wg1"}, nil), "UNDELETABLE=wg0")
	if err == nil || !strings.Contains(output, "could not delete links for recreation: wg0") {
		t.Fatalf("error = %v, output = %s", err, output)
	}
	if got := calls[len(calls)-1]; got != "networkctl reload" {
		t.Fatalf("the deleted link wg1 is not restored: %q", calls)
	}
}

func TestNetworkdWaitLinkCommand(t *testing.T) {
	sandbox := newNetworkdSandbox(t, "wg0")
	if calls, output, err := sandbox.run(networkdWaitLinkCommand("wg0")); err != nil || calls[0] != "" {
		t.Fatalf("existing link: calls = %q, error = %v: %s", calls, err, output)
	}

	sandbox = newNetworkdSandbox(t)
	sandbox.command("sleep", "echo sleep >> \"$SANDBOX/calls\"\n: > \"$SANDBOX/links/wg0\"\n")
	if calls, output, err := sandbox.run(networkdWaitLinkCommand("wg0")); err != nil || len(calls) != 1 {
		t.Fatalf("returning link: calls = %q, error = %v: %s", calls, err, output)
	}

	sandbox = newNetworkdSandbox(t)
	calls, output, err := sandbox.run(networkdWaitLinkCommand("wg0"))
	if err == nil || !strings.Contains(output, "networkd did not recreate link wg0 within 30s") {
		t.Fatalf("missing link: error = %v, output = %s", err, output)
	}
	if len(calls) != networkdRecreateTimeoutSeconds {
		t.Fatalf("waited %d times, want %d", len(calls), networkdRecreateTimeoutSeconds)
	}
}

func TestCompileNetworkdRecreateGraph(t *testing.T) {
	resourceGraph := compileGraphInline(t, `
script "refresh" {
  mode = "once"
  run  = "true"
}

component "tunnel" {
  systemd {
    networkd {
      netdev "10-wg1" {
        content = "[NetDev]\nName=wg1\nKind=wireguard\n"
        activation {
          recreate    = ["wg1"]
          reconfigure = ["wg1"]
          post_reload = global.script.refresh
        }
      }
    }
  }
}

host "server1" {
  components = [component.tunnel]
  systemd {
    networkd {
      netdev "10-wg0" {
        netdev = {
          Name = "wg0"
          Kind = "wireguard"
        }
        activation {
          recreate = ["wg0"]
        }
      }
    }
  }
}
`)
	reload := "host.server1.systemd.networkd.restart"
	wg0 := operationFor(resourceGraph, `host.server1.systemd.networkd.recreate["wg0"]`)
	wg1 := operationFor(resourceGraph, `host.server1.systemd.networkd.recreate["wg1"]`)
	reconfigure := operationFor(resourceGraph, `host.server1.systemd.networkd.reconfigure["wg1"]`)
	post := operationFor(resourceGraph, `host.server1.script["refresh"]`)
	if wg0 == nil || wg1 == nil || reconfigure == nil || post == nil {
		t.Fatalf("missing operations: %#v", resourceGraph.Operations)
	}
	if !containsString(wg0.DependsOn, reload) || !containsString(wg1.DependsOn, wg0.Address) ||
		!containsString(reconfigure.DependsOn, wg1.Address) || !containsString(post.DependsOn, wg1.Address) {
		t.Fatalf("dependencies: wg0=%q wg1=%q reconfigure=%q post=%q", wg0.DependsOn, wg1.DependsOn, reconfigure.DependsOn, post.DependsOn)
	}
	if len(wg1.TriggeredBy) != 1 || wg1.TriggeredBy[0] != `host.server1.components.tunnel.systemd.networkd.netdev["10-wg1"]` {
		t.Fatalf("wg1 triggers = %q", wg1.TriggeredBy)
	}
	if !IsNetworkdRecreateAddress(wg0.Address) || IsNetworkdRecreateAddress(reconfigure.Address) {
		t.Fatal("recreate addresses are not recognized")
	}
}
