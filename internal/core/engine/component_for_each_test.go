package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/mofelee/debianform/internal/core/graph"
	corestate "github.com/mofelee/debianform/internal/core/state"
)

// scriptOutputProvider also reports the outputs of scripts, which the memory
// provider does not.
type scriptOutputProvider struct{ *MemoryProvider }

func (p scriptOutputProvider) RunOperation(ctx context.Context, operation graph.Operation) (OperationResult, error) {
	result, err := p.MemoryProvider.RunOperation(ctx, operation)
	if err != nil || operation.ScriptPayload == nil {
		return result, err
	}
	result.Outputs = map[string]map[string]any{}
	for _, output := range operation.ScriptPayload.Outputs {
		result.Outputs[output.Address] = map[string]any{"path": output.Path, "sha256": "x"}
	}
	return result, nil
}

// planForEach plans the config against the stored state and returns the changed
// addresses with their actions.
func planForEach(t *testing.T, backend Backend, config string) (Plan, map[string]string) {
	t.Helper()
	program, resourceGraph := fixtureProgramAndGraph(t, writeEngineConfig(t, config))
	plan, err := Engine{Backend: backend, Provider: scriptOutputProvider{NewMemoryProvider()}}.Plan(context.Background(), program, resourceGraph, Options{})
	if err != nil {
		t.Fatal(err)
	}
	changes := map[string]string{}
	for _, step := range plan.Steps {
		if step.Action != ActionNoOp {
			changes[step.Address] = step.Action
		}
	}
	return plan, changes
}

func applyForEach(t *testing.T, backend Backend, config string) Plan {
	t.Helper()
	program, resourceGraph := fixtureProgramAndGraph(t, writeEngineConfig(t, config))
	plan, err := Engine{Backend: backend, Provider: scriptOutputProvider{NewMemoryProvider()}}.Apply(context.Background(), program, resourceGraph, Options{})
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func TestComponentForEachChangesOnlyOneInstance(t *testing.T) {
	config := func(items, lifecycle string) string {
		return fmt.Sprintf(`
component "link" {
  input "name" { type = string }
  input "port" { type = number }
  script "reload" { run = "true" }
  files {
    file "config" {
      path      = "/etc/${input.name}"
      content   = "${input.port}"
      on_change = script.reload
      %s
    }
  }
}
host "h" {
  component "link" {
    for_each = { %s }
    source   = component.link
    inputs   = { name = each.key, port = each.value }
  }
}
`, lifecycle, items)
	}
	address := func(key string) string {
		return fmt.Sprintf(`host.h.components.link["%s"].files.file["/etc/%s"]`, key, key)
	}
	backend := NewMemoryBackend()
	applyForEach(t, backend, config(`b = 2, "c.d" = 3`, ""))

	for _, tt := range []struct {
		name, items string
		want        map[string]string
		operations  int
	}{
		{"unchanged and reordered", `"c.d" = 3, b = 2`, map[string]string{}, 0},
		{"change one", `b = 2, "c.d" = 4`, map[string]string{address("c.d"): ActionUpdate}, 1},
		{"add before the others", `a = 1, b = 2, "c.d" = 3`, map[string]string{address("a"): ActionCreate}, 1},
		{"remove one", `"c.d" = 3`, map[string]string{address("b"): ActionDestroy}, 0},
		{"remove all", ``, map[string]string{address("b"): ActionDestroy, address("c.d"): ActionDestroy}, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			plan, changes := planForEach(t, backend, config(tt.items, ""))
			if !reflect.DeepEqual(changes, tt.want) || len(plan.Operations) != tt.operations {
				t.Fatalf("changes = %v, operations = %d, want %v and %d", changes, len(plan.Operations), tt.want, tt.operations)
			}
		})
	}

	const protect = "lifecycle { prevent_destroy = true }"
	protected := NewMemoryBackend()
	applyForEach(t, protected, config("a = 1", protect))
	program, resourceGraph := fixtureProgramAndGraph(t, writeEngineConfig(t, config("", protect)))
	_, err := Engine{Backend: protected, Provider: scriptOutputProvider{NewMemoryProvider()}}.Plan(context.Background(), program, resourceGraph, Options{})
	if err == nil || !strings.Contains(err.Error(), "prevent_destroy") || !strings.Contains(err.Error(), address("a")) {
		t.Fatalf("error = %v, want prevent_destroy for %s", err, address("a"))
	}
}

// Migrating an existing mount changes state addresses only. The state is encoded
// and decoded first, because decoded values have other Go types.
func TestMovedIntoForEachChangesNothingRemote(t *testing.T) {
	const components = `
component "link" {
  input "name" { type = string }
  input "token" {
    type      = string
    sensitive = true
  }
  script "render" {
    run     = "true"
    outputs = ["/var/lib/${input.name}.out"]
  }
  script "reload" { run = "true" }
  apt {
    source_file "tools" {
      path    = "/etc/apt/sources.list.d/${input.name}.list"
      content = "# none\n"
    }
  }
  packages { install = ["${input.name}-tools"] }
  directories {
    directory "state" { path = "/var/lib/${input.name}" }
  }
  files {
    file "config" {
      path      = "/etc/${input.name}.conf"
      content   = "plain"
      on_change = script.render
    }
    file "token" {
      path    = "/etc/${input.name}.token"
      content = input.token
    }
  }
  systemd {
    service_unit "worker" {
      name          = "${input.name}-worker"
      run           = ["/usr/bin/sleep", "infinity"]
      change_action = "restart"
    }
    networkd {
      netdev "link" {
        path = "/etc/systemd/network/${input.name}.netdev"
        content = "[NetDev]\nName=${input.name}\nKind=dummy\n"
      }
      network "link" {
        path = "/etc/systemd/network/${input.name}.network"
        content = "[Match]\nName=${input.name}\n"
        activation {
          reconfigure = [input.name]
          post_reload = script.reload
        }
      }
    }
  }
  services {
    service "worker" { name = "${input.name}-worker" }
  }
}
component "tool" {
  type    = "source"
  version = "1"
  source {
    url    = "https://example.com/tool.tar.gz"
    sha256 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
  }
  extract {
    format           = "tar.gz"
    strip_components = 1
  }
  build {
    commands = [["make"]]
    output   = "tool"
    packages = ["gcc"]
  }
  install { path = "/usr/local/bin/tool" }
  groups {
    group "app" {}
  }
  users {
    user "app" {
      group               = "app"
      ssh_authorized_keys = ["ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIEFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFB a"]
    }
  }
}
`
	const before = components + `
host "h" {
  component "link_a" {
    source = component.link
    inputs = { name = "a", token = "t" }
  }
  component "link_b" {
    source = component.link
    inputs = { name = "b", token = "t" }
  }
  component "tool_x" { source = component.tool }
}
`
	const after = components + `
host "h" {
  component "link" {
    for_each = toset(["a", "b"])
    source   = component.link
    inputs   = { name = each.key, token = "t" }
  }
  component "tool" {
    for_each = toset(["x"])
    source   = component.tool
  }
}
`
	const moves = `
moved {
  from = component.link_a
  to   = component.link["a"]
}
moved {
  from = component.link_b
  to   = component.link["b"]
}
moved {
  from = component.tool_x
  to   = component.tool["x"]
}
`
	program, _ := fixtureProgramAndGraph(t, writeEngineConfig(t, before))
	host := program.Hosts[0]
	applied := NewMemoryBackend()
	applyForEach(t, applied, before)
	st, err := applied.Read(context.Background(), host)
	if err != nil {
		t.Fatal(err)
	}
	data, err := corestate.Encode(st)
	if err != nil {
		t.Fatal(err)
	}
	if st, err = corestate.Decode(data, "h"); err != nil {
		t.Fatal(err)
	}
	backend := NewMemoryBackend()
	if _, err := backend.Write(context.Background(), host, st); err != nil {
		t.Fatal(err)
	}

	plan := applyForEach(t, backend, moves+after)
	changed := []string{}
	for _, step := range plan.Steps {
		if step.Action != ActionNoOp {
			changed = append(changed, step.Action+" "+step.Address+": "+step.Summary)
		}
	}
	if len(changed) != 0 || len(plan.Operations) != 0 || len(plan.Moves) != len(st.Resources) {
		t.Fatalf("moves = %d of %d, operations = %d, changes:\n%s", len(plan.Moves), len(st.Resources), len(plan.Operations), strings.Join(changed, "\n"))
	}
	for _, move := range plan.Moves {
		want := strings.NewReplacer(".link_a.", `.link["a"].`, ".link_b.", `.link["b"].`, ".tool_x.", `.tool["x"].`).Replace(move.From)
		if move.To != want {
			t.Fatalf("move %s -> %s, want %s", move.From, move.To, want)
		}
	}

	moved, err := backend.Read(context.Background(), host)
	if err != nil {
		t.Fatal(err)
	}
	data, err = json.Marshal(moved)
	if err != nil {
		t.Fatal(err)
	}
	for _, old := range []string{"link_a.", "link_b.", "tool_x."} {
		if strings.Contains(string(data), "components."+old) {
			t.Fatalf("state still refers to %s", old)
		}
	}
	for name, config := range map[string]string{"block kept": moves + after, "block removed": after} {
		if plan, changes := planForEach(t, backend, config); len(changes)+len(plan.Moves)+len(plan.Operations) != 0 {
			t.Fatalf("%s: changes = %v, moves = %v", name, changes, plan.Moves)
		}
	}
}
