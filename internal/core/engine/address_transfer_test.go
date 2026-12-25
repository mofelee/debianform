package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mofelee/debianform/internal/core/graph"
	"github.com/mofelee/debianform/internal/core/ir"
	corestate "github.com/mofelee/debianform/internal/core/state"
)

// fileShellRunner runs provider scripts locally and accepts file content. It
// rejects scripts that would reach the services or links of the test machine.
type fileShellRunner struct{ countingLocalRunner }

func (r *fileShellRunner) Run(ctx context.Context, host, script string) (Result, error) {
	for _, command := range []string{"systemctl", "networkctl", "ip link"} {
		if strings.Contains(script, command) {
			return Result{}, fmt.Errorf("refusing to run %s on the test machine", command)
		}
	}
	return r.countingLocalRunner.Run(ctx, host, script)
}

func (r *fileShellRunner) RunInput(ctx context.Context, host, script string, input io.Reader) (Result, error) {
	r.mu.Lock()
	r.scripts = append(r.scripts, script)
	r.mu.Unlock()
	cmd := exec.CommandContext(ctx, "sh", "-c", script)
	cmd.Stdin = input
	output, err := cmd.CombinedOutput()
	if err != nil {
		return Result{}, fmt.Errorf("local shell failed: %w: %s", err, output)
	}
	return Result{}, nil
}

func (r *fileShellRunner) removed(path string) bool {
	for _, script := range r.scripts {
		if strings.Contains(script, "rm -f -- "+shellQuote(path)) {
			return true
		}
	}
	return false
}

func currentOwner(t *testing.T) (string, string) {
	t.Helper()
	current, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	group, err := user.LookupGroupId(current.Gid)
	if err != nil {
		t.Fatal(err)
	}
	return current.Username, group.Name
}

func stepActions(plan Plan) map[string]string {
	out := map[string]string{}
	for _, step := range plan.Steps {
		out[step.Address] = step.Action
	}
	return out
}

func hostState(t *testing.T, backend Backend) corestate.State {
	t.Helper()
	st, err := backend.Read(context.Background(), ir.HostSpec{Name: "server1"})
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestAddressChangeKeepsRemoteFile(t *testing.T) {
	owner, group := currentOwner(t)
	const content = `[NetDev]\nName=dbf-test0\nKind=dummy\n`
	component := func(name, label, path, content string) string {
		return fmt.Sprintf(`
component %q {
  files {
    file %q {
      path    = %q
      owner   = %q
      group   = %q
      mode    = "0644"
      content = "%s"
    }
  }
}
host "server1" { components = [component.%s] }
`, name, label, path, owner, group, content, name)
	}
	native := func(label, path string) string {
		return fmt.Sprintf(`
host "server1" {
  systemd {
    networkd {
      netdev %q {
        path    = %q
        owner   = %q
        group   = %q
        mode    = "0644"
        content = "%s"
      }
    }
  }
}
`, label, path, owner, group, content)
	}
	onHost := func(path string) string {
		return fmt.Sprintf(`
host "server1" {
  files {
    file "moved" {
      path    = %q
      owner   = %q
      group   = %q
      mode    = "0644"
      content = "%s"
    }
  }
}
`, path, owner, group, content)
	}
	for _, test := range []struct {
		name   string
		before func(path string) string
		after  func(path string) string
		action string
	}{
		{name: "file label", action: ActionNoOp,
			before: func(path string) string { return component("app", "old", path, content) },
			after:  func(path string) string { return component("app", "new", path, content) }},
		{name: "networkd label", action: ActionAdopt,
			before: func(path string) string { return native("10-old", path) },
			after:  func(path string) string { return native("10-new", path) }},
		{name: "component and content", action: ActionUpdate,
			before: func(path string) string { return component("one", "file", path, content) },
			after:  func(path string) string { return component("two", "file", path, content+`MTUBytes=1400\n`) }},
		{name: "component", action: ActionAdopt,
			before: func(path string) string { return component("one", "file", path, content) },
			after:  func(path string) string { return component("two", "file", path, content) }},
		{name: "component to host", action: ActionAdopt,
			before: func(path string) string { return component("app", "file", path, content) }, after: onHost},
		{name: "file to networkd", action: ActionAdopt, before: onHost,
			after: func(path string) string { return native("10-test", path) }},
		{name: "networkd to file", action: ActionAdopt, after: onHost,
			before: func(path string) string { return native("10-test", path) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			path := filepath.Join(t.TempDir(), "10-test.netdev")
			backend := NewMemoryBackend()
			beforeProgram, beforeGraph := fixtureProgramAndGraph(t, writeEngineConfig(t, test.before(path)))
			// Operations would call systemd on the machine running the tests.
			beforeGraph.Operations = nil
			if _, err := (Engine{Backend: backend, Provider: NewNativeProvider(&fileShellRunner{})}).Apply(ctx, beforeProgram, beforeGraph, Options{}); err != nil {
				t.Fatal(err)
			}

			runner := &fileShellRunner{}
			engine := Engine{Backend: backend, Provider: NewNativeProvider(runner)}
			afterProgram, afterGraph := fixtureProgramAndGraph(t, writeEngineConfig(t, test.after(path)))
			plan, err := engine.Plan(ctx, afterProgram, afterGraph, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if test.action == ActionAdopt && len(plan.Operations) != 0 {
				t.Fatalf("unchanged content triggers operations: %#v", plan.Operations)
			}
			afterGraph.Operations = nil
			plan, err = engine.Apply(ctx, afterProgram, afterGraph, Options{})
			if err != nil {
				t.Fatal(err)
			}
			newAddress := afterGraph.Nodes[0].Address
			want := map[string]string{beforeGraph.Nodes[0].Address: ActionForget, newAddress: test.action}
			if test.action == ActionNoOp {
				// files.file addresses use the path, so the label is not part of them.
				want = map[string]string{}
			}
			if got := stepActions(plan); fmt.Sprint(got) != fmt.Sprint(want) {
				t.Fatalf("actions = %v, want %v", got, want)
			}
			if runner.removed(path) {
				t.Fatalf("apply removed the remote object: %q", runner.scripts)
			}
			if _, err := os.Stat(path); err != nil {
				t.Fatal(err)
			}
			resources := hostState(t, backend).Resources
			if len(resources) != 1 || resources[newAddress].Ownership != "managed" {
				t.Fatalf("state = %#v, want one managed record", resources)
			}
			next, err := engine.Plan(ctx, afterProgram, afterGraph, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if len(next.Steps) != 0 {
				t.Fatalf("next plan = %v, want no changes", stepActions(next))
			}
		})
	}
}

func transferNode(address, kind string, desired map[string]any) graph.Node {
	desired = cloneMap(desired)
	desired["ensure"] = "present"
	return graph.Node{Host: "server1", Address: "host.server1." + address, Kind: kind, Desired: desired}
}

type transferFixture struct {
	backend  *MemoryBackend
	provider *MemoryProvider
	engine   Engine
	program  *ir.Program
}

func newTransferFixture() transferFixture {
	backend, provider := NewMemoryBackend(), NewMemoryProvider()
	return transferFixture{
		backend: backend, provider: provider,
		engine:  Engine{Backend: backend, Provider: provider},
		program: &ir.Program{Hosts: []ir.HostSpec{{Name: "server1"}}},
	}
}

func (f transferFixture) observe(node graph.Node) {
	f.provider.Observed[node.Address] = Observed{Exists: true, DesiredDigest: corestate.DesiredDigest(node.Desired)}
}

func (f transferFixture) apply(t *testing.T, nodes ...graph.Node) Plan {
	t.Helper()
	plan, err := f.engine.Apply(context.Background(), f.program, &graph.ResourceGraph{Nodes: nodes}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func TestAddressTransferCoversResourceKinds(t *testing.T) {
	path := map[string]any{"path": "/srv/object"}
	for _, test := range []struct {
		from, to    string
		old, latest map[string]any
	}{
		{from: "file", old: path},
		{from: "secret", old: path},
		{from: "systemd_unit", old: path},
		{from: "nftables_file", old: path},
		{from: "networkd_netdev", old: map[string]any{"path": "/srv/object", "name": "wg0"}},
		{from: "networkd_network", old: path},
		{from: "apt_source_file", old: map[string]any{"path": "/srv/object", "on_destroy": "restore"}},
		{from: "apt_signing_key", old: path},
		{from: "component_download", old: path},
		{from: "component_build", old: map[string]any{"output_path": "/srv/object"}},
		{from: "component_binary", old: path},
		{from: "component_file", old: path},
		{from: "component_ca_certificate", old: path},
		{from: "component_archive", old: path},
		{from: "directory", old: path},
		{from: "package", old: map[string]any{"name": "curl"}},
		{from: "group", old: map[string]any{"name": "app"}},
		{from: "user", old: map[string]any{"name": "app"}},
		{from: "user_group_membership", old: map[string]any{"user": "app", "group": "docker"}},
		{from: "service", old: map[string]any{"name": "nginx", "unit": "nginx.service"}},
		{from: "kernel_module", old: map[string]any{"name": "tcp_bbr"}},
		{from: "sysctl", old: map[string]any{"key": "net.core.somaxconn", "value": "1024"}},
		{from: "docker_compose_project", old: map[string]any{"project": "app", "state": "running"}},
		{from: "ssh_authorized_key", old: map[string]any{"user": "app", "key": "ssh-ed25519 AAAA old@example"},
			latest: map[string]any{"user": "app", "key": "ssh-ed25519 AAAA new@example"}},
		{from: "file", to: "networkd_netdev", old: path},
		{from: "file", to: "networkd_network", old: path},
		{from: "file", to: "systemd_unit", old: path},
		{from: "file", to: "secret", old: path},
		{from: "networkd_netdev", to: "file", old: path},
		{from: "file", to: "nftables_file", old: path, latest: map[string]any{"path": "/srv/./object"}},
		{from: "file", to: "sysctl", old: map[string]any{"path": sysctlPath("net.core.somaxconn")},
			latest: map[string]any{"key": "net.core.somaxconn", "value": "1024"}},
	} {
		to := test.to
		if to == "" {
			to = test.from
		}
		latest := test.latest
		if latest == nil {
			latest = test.old
		}
		t.Run(test.from+" to "+to, func(t *testing.T) {
			f := newTransferFixture()
			before := transferNode("components.a.old", test.from, test.old)
			after := transferNode("components.b.new", to, latest)
			after.Desired["component"] = "b"
			f.apply(t, before)
			f.observe(after)
			plan := f.apply(t, after)
			if len(f.provider.Destroyed) != 0 {
				t.Fatalf("destroyed %v", f.provider.Destroyed)
			}
			if got := stepActions(plan); got[before.Address] != ActionForget || got[after.Address] != ActionAdopt || len(got) != 2 {
				t.Fatalf("actions = %v, want forget and adopt", got)
			}
			resources := hostState(t, f.backend).Resources
			if len(resources) != 1 || resources[after.Address].Ownership != "managed" || resources[after.Address].Kind != to {
				t.Fatalf("state = %#v, want one managed record", resources)
			}
			if next := f.apply(t, after); len(next.Steps) != 0 {
				t.Fatalf("next apply = %v, want no changes", stepActions(next))
			}
			// The inherited ownership still removes a truly orphaned object.
			f.apply(t)
			if len(f.provider.Destroyed) != 1 || f.provider.Destroyed[0] != after.Address {
				t.Fatalf("destroyed = %v, want %s", f.provider.Destroyed, after.Address)
			}
		})
	}
}

func TestAddressChangeStillDestroysUnmanagedObjects(t *testing.T) {
	old := transferNode("old", "file", map[string]any{"path": "/srv/object"})
	absent := transferNode("new", "file", map[string]any{"path": "/srv/object"})
	absent.Desired["ensure"] = "absent"
	project := transferNode("old", "docker_compose_project", map[string]any{"project": "app", "state": "running"})
	absentProject := transferNode("new", "docker_compose_project", map[string]any{"project": "app", "state": "absent"})
	otherHost := transferNode("new", "file", map[string]any{"path": "/srv/object"})
	otherHost.Host, otherHost.Address = "server2", "host.server2.new"
	for name, test := range map[string]struct{ before, after graph.Node }{
		"ensure absent":        {old, absent},
		"compose state absent": {project, absentProject},
		"other path":           {old, transferNode("new", "file", map[string]any{"path": "/srv/other"})},
		"other host":           {old, otherHost},
		"file to directory":    {old, transferNode("new", "directory", map[string]any{"path": "/srv/object"})},
		"package to group": {transferNode("old", "package", map[string]any{"name": "docker"}),
			transferNode("new", "group", map[string]any{"name": "docker"})},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTransferFixture()
			f.program.Hosts = append(f.program.Hosts, ir.HostSpec{Name: "server2"})
			f.apply(t, test.before)
			f.apply(t, test.after)
			if len(f.provider.Destroyed) != 1 || f.provider.Destroyed[0] != test.before.Address {
				t.Fatalf("destroyed = %v, want %s", f.provider.Destroyed, test.before.Address)
			}
		})
	}
}

func TestPreventDestroyAppliesOnlyWhenAddressChangeDestroys(t *testing.T) {
	f := newTransferFixture()
	before := transferNode("old", "file", map[string]any{"path": "/srv/object"})
	before.Lifecycle = &ir.LifecycleSpec{PreventDestroy: true}
	f.apply(t, before)
	after := transferNode("new", "file", map[string]any{"path": "/srv/object"})
	after.Lifecycle = &ir.LifecycleSpec{PreventDestroy: true}

	absent := transferNode("new", "file", map[string]any{"path": "/srv/object"})
	absent.Desired["ensure"] = "absent"
	for _, nodes := range [][]graph.Node{nil, {absent}} {
		_, err := f.engine.Apply(context.Background(), f.program, &graph.ResourceGraph{Nodes: nodes}, Options{})
		if err == nil || !strings.Contains(err.Error(), "prevent_destroy") {
			t.Fatalf("error = %v, want prevent_destroy", err)
		}
	}
	f.apply(t, after)
	record := hostState(t, f.backend).Resources[after.Address]
	if record.Lifecycle == nil || !record.Lifecycle.PreventDestroy {
		t.Fatalf("record = %#v, want lifecycle from the new declaration", record)
	}
}

func TestAddressTransferOwnership(t *testing.T) {
	object := map[string]any{"path": "/srv/object"}
	t.Run("adopted stays adopted when content changes", func(t *testing.T) {
		f := newTransferFixture()
		before := transferNode("old", "file", object)
		f.observe(before)
		f.apply(t, before)
		after := transferNode("new", "file", map[string]any{"path": "/srv/object", "content": "changed"})
		if got := stepActions(f.apply(t, after)); got[after.Address] != ActionUpdate {
			t.Fatalf("actions = %v, want update", got)
		}
		if got := hostState(t, f.backend).Resources[after.Address].Ownership; got != "adopted" {
			t.Fatalf("ownership = %q, want adopted", got)
		}
	})
	t.Run("adopted sharer becomes managed", func(t *testing.T) {
		f := newTransferFixture()
		first := transferNode("first", "directory", object)
		second := transferNode("second", "directory", object)
		f.apply(t, first)
		f.observe(second)
		f.apply(t, first, second)
		if got := hostState(t, f.backend).Resources[second.Address].Ownership; got != "adopted" {
			t.Fatalf("ownership = %q, want adopted before the transfer", got)
		}
		f.apply(t, second)
		if got := hostState(t, f.backend).Resources[second.Address].Ownership; got != "managed" {
			t.Fatalf("ownership = %q, want managed", got)
		}
	})
	t.Run("membership does not grant account ownership", func(t *testing.T) {
		f := newTransferFixture()
		membership := transferNode("membership", "user_group_membership", map[string]any{"user": "app", "group": "docker"})
		account := transferNode("account", "user", map[string]any{"name": "app", "groups": []string{"docker"}})
		f.apply(t, membership)
		f.observe(account)
		f.apply(t, account)
		if len(f.provider.Destroyed) != 0 {
			t.Fatalf("destroyed = %v, want membership kept", f.provider.Destroyed)
		}
		if got := hostState(t, f.backend).Resources[account.Address].Ownership; got != "adopted" {
			t.Fatalf("ownership = %q, want adopted", got)
		}
	})
	t.Run("record that is never destroyed does not grant removal", func(t *testing.T) {
		f := newTransferFixture()
		source := transferNode("source", "apt_source_file", map[string]any{"path": "/srv/object", "on_destroy": "keep"})
		file := transferNode("file", "file", object)
		f.apply(t, source)
		f.observe(file)
		f.apply(t, file)
		if got := hostState(t, f.backend).Resources[file.Address].Ownership; got != "adopted" {
			t.Fatalf("ownership = %q, want adopted", got)
		}
	})
}

func TestFailedAddressTransferKeepsOldRecord(t *testing.T) {
	f := newTransferFixture()
	before := transferNode("old", "file", map[string]any{"path": "/srv/object"})
	f.observe(before)
	f.apply(t, before)
	after := transferNode("new", "file", map[string]any{"path": "/srv/object", "content": "changed"})
	f.provider.FailApplyAt = after.Address
	if _, err := f.engine.Apply(context.Background(), f.program, &graph.ResourceGraph{Nodes: []graph.Node{after}}, Options{}); err == nil {
		t.Fatal("apply succeeded, want injected failure")
	}
	if resources := hostState(t, f.backend).Resources; len(resources) != 1 || resources[before.Address].Ownership != "adopted" {
		t.Fatalf("state = %#v, want the old record", resources)
	}
	f.provider.FailApplyAt = ""
	f.apply(t, after)
	if resources := hostState(t, f.backend).Resources; len(resources) != 1 || resources[after.Address].Ownership != "adopted" {
		t.Fatalf("state = %#v, want the transferred record", resources)
	}
}

func TestAddressTransferKeepsDependencies(t *testing.T) {
	f := newTransferFixture()
	before := transferNode("old", "file", map[string]any{"path": "/srv/object"})
	dependent := transferNode("dependent", "service", map[string]any{"name": "app"})
	dependent.DependsOn = []string{before.Address}
	f.apply(t, before, dependent)
	after := transferNode("new", "file", map[string]any{"path": "/srv/object"})
	dependent.DependsOn = []string{after.Address}
	f.apply(t, after, dependent)
	if got := hostState(t, f.backend).Resources[dependent.Address].DependsOn; len(got) != 1 || got[0] != after.Address {
		t.Fatalf("depends_on = %v, want %s", got, after.Address)
	}
}

func TestTransferredRecordKeepsProviderBaselines(t *testing.T) {
	roundTrip := func(resource corestate.Resource) corestate.Resource {
		data, err := json.Marshal(resource)
		if err != nil {
			t.Fatal(err)
		}
		var out corestate.Resource
		if err := json.Unmarshal(data, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	resolve := func(before, after graph.Node, observed map[string]any) *corestate.Resource {
		transfers := newAddressTransfers()
		record := roundTrip(resourceStateForStep(Step{Host: "server1", Node: before}, observed, ""))
		transfers.resolveHost(corestate.State{Resources: map[string]corestate.Resource{before.Address: record}}, []graph.Node{after})
		prior := transfers.priors[after.Address]
		if prior == nil {
			t.Fatal("record was not transferred")
		}
		return prior
	}

	unit := map[string]any{
		"name": "app.service", "path": "/etc/systemd/system/app.service", "change_action": "restart",
		"component": "a", "summary": ir.ContentSummary{SHA256: "abc", Bytes: 3},
	}
	before := transferNode("components.a.unit", "systemd_unit", unit)
	after := transferNode("components.b.unit", "systemd_unit", unit)
	after.Desired["component"] = "b"
	prior := resolve(before, after, map[string]any{changeActionDigestObservedField: corestate.DesiredDigest(before.Desired)})
	if changeActionCompletionPending(after, prior) {
		t.Fatal("component change re-runs a completed change action")
	}
	changed := transferNode("components.b.unit", "systemd_unit", unit)
	changed.Desired["content"] = "changed"
	prior = resolve(before, changed, map[string]any{changeActionDigestObservedField: corestate.DesiredDigest(before.Desired)})
	if !changeActionCompletionPending(changed, prior) {
		t.Fatal("content change was recorded as completed")
	}

	source := map[string]any{"path": "/etc/apt/sources.list", "on_destroy": "restore"}
	prior = resolve(transferNode("old", "apt_source_file", source), transferNode("new", "apt_source_file", source),
		map[string]any{"original_exists": true, "original_content": "vendor"})
	if !hasAPTSourceOriginal(prior.Observed) || prior.Observed["original_content"] != "vendor" {
		// SanitizeObserved only rewrites "content"; the baseline must survive verbatim.
		t.Fatalf("observed = %#v, want the original baseline", prior.Observed)
	}
}
