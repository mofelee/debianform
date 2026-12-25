package merge

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/mofelee/debianform/internal/core/ir"
)

const mountComponents = `
component "agent" {
  input "listen" { type = string }
  input "level" {
    type    = string
    default = "info"
  }
  files {
    file "/etc/agent" { content = "${target.name} ${input.listen} ${input.level}" }
  }
}
component "other" {
  files {
    file "/etc/other" { content = "other" }
  }
}
`

func compiledHost(t *testing.T, program *ir.Program, name string) ir.HostSpec {
	t.Helper()
	for _, host := range program.Hosts {
		if host.Name == name {
			return host
		}
	}
	t.Fatalf("host %q was not compiled", name)
	return ir.HostSpec{}
}

// mountSummary maps instance names to template and /etc/agent content.
func mountSummary(host ir.HostSpec) map[string]string {
	out := map[string]string{}
	for _, component := range host.Components {
		out[component.Name] = component.Template
		if file, ok := component.Files.Files["/etc/agent"]; ok {
			out[component.Name] += ": " + file.Content
		}
	}
	return out
}

func TestCompileProfileComponentMounts(t *testing.T) {
	const profiles = mountComponents + `
profile "base" {
  components = [component.other]
}
profile "agent" {
  imports = [profile.base]
  component "agent" {
    source = component.agent
    inputs = {
      listen = "local"
      level  = "warn"
    }
  }
}
profile "public" {
  imports = [profile.agent]
  component "agent" { inputs = { listen = "public" } }
}
profile "quiet" {
  component "agent" { inputs = { level = "error" } }
}
profile "agent_as_other" {
  component "agent" { source = component.other }
}
`
	tests := []struct {
		name string
		host string
		want map[string]string
	}{
		{"nested imports", `imports = [profile.agent]`,
			map[string]string{"other": "other", "agent": "agent: h local warn"}},
		{"profile overrides its import", `imports = [profile.public]`,
			map[string]string{"other": "other", "agent": "agent: h public warn"}},
		{"later profile overrides an earlier one", `imports = [profile.agent, profile.quiet]`,
			map[string]string{"other": "other", "agent": "agent: h local error"}},
		{"later import wins again", `imports = [profile.public, profile.agent]`,
			map[string]string{"other": "other", "agent": "agent: h local warn"}},
		{"host input wins", `
  imports = [profile.public]
  component "agent" { inputs = { listen = "host" } }`,
			map[string]string{"other": "other", "agent": "agent: h host warn"}},
		{"same source merges", `
  imports    = [profile.agent]
  components = [component.other]
  component "agent" {
    source = component.agent
    inputs = { listen = "host" }
  }`,
			map[string]string{"other": "other", "agent": "agent: h host warn"}},
		{"unset input returns to the default", `
  imports = [profile.agent]
  component "agent" { inputs = { level = unset() } }`,
			map[string]string{"other": "other", "agent": "agent: h local info"}},
		{"forced inputs discard inherited inputs", `
  imports = [profile.agent]
  component "agent" { inputs = force({ listen = "host" }) }`,
			map[string]string{"other": "other", "agent": "agent: h host info"}},
		{"forced source discards inherited inputs", `
  imports = [profile.agent]
  component "agent" { source = force(component.other) }
  component "other" { source = unset() }`,
			map[string]string{"agent": "other"}},
		{"host resolves a conflict between profiles", `
  imports = [profile.agent_as_other, profile.agent]
  component "agent" {
    source = force(component.agent)
    inputs = { listen = "host" }
  }`,
			map[string]string{"other": "other", "agent": "agent: h host info"}},
		{"host removes a conflicting mount", `
  imports = [profile.agent_as_other, profile.agent]
  component "agent" { source = unset() }`,
			map[string]string{"other": "other"}},
		{"second instance is added", `
  imports = [profile.agent]
  component "agent_two" { source = component.other }
  component "other" { source = unset() }`,
			map[string]string{"agent": "agent: h local warn", "agent_two": "other"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			program := compileInline(t, profiles+"host \"h\" {\n"+test.host+"\n}\n")
			if got := mountSummary(compiledHost(t, program, "h")); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("mounts = %v, want %v", got, test.want)
			}
		})
	}
}

func TestCompileProfileComponentUsesFinalHostAsTarget(t *testing.T) {
	program := compileInline(t, mountComponents+`
profile "agent" {
  component "agent" {
    source = component.agent
    inputs = { listen = "local" }
  }
}
host "h1" { imports = [profile.agent] }
host "h2" {
  imports = [profile.agent]
  component "agent" { inputs = { listen = "host" } }
}
host "h3" { imports = [profile.agent] }
`)
	// h2's override must not leak into the shared profile declaration.
	for name, want := range map[string]string{"h1": "h1 local info", "h2": "h2 host info", "h3": "h3 local info"} {
		if got := mountSummary(compiledHost(t, program, name))["agent"]; got != "agent: "+want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

func TestCompileProfileComponentErrorsShowLocations(t *testing.T) {
	const agentProfile = mountComponents + `
profile "agent" {
  component "agent" {
    source = component.agent
    inputs = { listen = "local" }
  }
}
`
	profileLocation := `:profile.agent.component["agent"]`
	hostLocation := `:host.h.component["agent"]`
	tests := []struct {
		name   string
		config string
		want   []string
	}{
		{"host source conflict", agentProfile + `
host "h" {
  imports = [profile.agent]
  component "agent" { source = component.other }
}`, []string{"uses component.other", "already mounted from component.agent", "force(component.other)", profileLocation, hostLocation}},
		{"shorthand source conflict", agentProfile + `
profile "bad" {
  component "other" { source = component.agent }
}
host "h" {
  imports    = [profile.bad]
  components = [component.other]
}`, []string{"uses component.other", `:profile.bad.component["other"]`, ":host.h.components[0]"}},
		{"conflict between profiles", agentProfile + `
profile "bad" {
  component "agent" { source = component.other }
}
host "h" { imports = [profile.agent, profile.bad] }`,
			[]string{"uses component.other", profileLocation, `:profile.bad.component["agent"]`, ":host.h)"}},
		{"required input after merge", mountComponents + `
profile "agent" {
  component "agent" {
    source = component.agent
    inputs = { level = "warn" }
  }
}
host "h" {
  imports = [profile.agent]
  component "agent" { inputs = { level = "error" } }
}`, []string{`input "listen" is required`, profileLocation, hostLocation}},
		{"required input on an untouched mount", mountComponents + `
profile "agent" {
  component "agent" { source = component.agent }
}
host "h" { imports = [profile.agent] }`,
			[]string{`input "listen" is required`, profileLocation, ":host.h)"}},
		{"unknown input", agentProfile + `
host "h" {
  imports = [profile.agent]
  component "agent" { inputs = { typo = "x" } }
}`, []string{"unknown input for component.agent", profileLocation, hostLocation}},
		{"before on an inherited input", agentProfile + `
host "h" {
  imports = [profile.agent]
  component "agent" { inputs = { listen = before(["x"]) } }
}`, []string{"before() cannot be used", profileLocation, hostLocation}},
		{"nothing to override", mountComponents + `
host "h" {
  component "agent" { inputs = { listen = "x" } }
}`, []string{"source is required", hostLocation}},
		{"nothing to remove", mountComponents + `
host "h" {
  component "agent" { source = unset() }
}`, []string{`cannot remove component instance "agent"`, hostLocation}},
		{"unset with inputs", agentProfile + `
host "h" {
  imports = [profile.agent]
  component "agent" {
    source = unset()
    inputs = {}
  }
}`, []string{"cannot be combined with other attributes"}},
		{"duplicate in one profile", mountComponents + `
profile "agent" {
  components = [component.other]
  component "other" { source = component.other }
}
host "h" { imports = [profile.agent] }`,
			[]string{`duplicate component instance "other"`, ":profile.agent.components[0]"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := parseOrCompileInline(t, test.config)
			if err == nil {
				t.Fatal("compile succeeded, want an error")
			}
			for _, want := range test.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %q", err, want)
				}
			}
		})
	}
}

func TestValidateRuntimeProfileComponentShowsLocations(t *testing.T) {
	cfg := parseInline(t, mountComponents+`
profile "agent" { components = [component.agent] }
host "h" { imports = [profile.agent] }
`)
	_, err := CompileWithOptions(cfg, CompileOptions{ValidateRuntimeTemplates: true})
	for _, want := range []string{`input "listen" is required`, ":profile.agent.components[0]", ":host.h)"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %v, want %q", err, want)
		}
	}
}

func TestCompileProfileComponentStagingRoot(t *testing.T) {
	program := compileInline(t, `
component "tool" {
  type = "binary"
  source {
    url    = "https://example.invalid/tool"
    sha256 = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
  }
  install { path = "/usr/local/bin/tool" }
}
profile "tool" {
  component "tool" {
    source       = component.tool
    staging_root = "/srv/profile"
  }
}
host "inherit" {
  imports = [profile.tool]
  component "tool" { inputs = {} }
}
host "override" {
  imports = [profile.tool]
  component "tool" { staging_root = "/srv/host" }
}
host "clear" {
  imports = [profile.tool]
  component "tool" { staging_root = unset() }
}
`)
	for name, want := range map[string]string{"inherit": "/srv/profile", "override": "/srv/host", "clear": ""} {
		if got := compiledHost(t, program, name).Components[0].StagingRoot; got != want {
			t.Errorf("%s staging root = %q, want %q", name, got, want)
		}
	}
}

func TestCompileProfileComponentSensitiveInputs(t *testing.T) {
	const secrets = `
variable "secret" {
  type      = string
  default   = "profile-secret"
  sensitive = true
}
component "vault" {
  input "token" {
    type      = string
    sensitive = true
  }
  input "extra" {
    type    = string
    default = ""
  }
  files {
    file "/etc/token" { content = input.token }
    file "/etc/extra" { content = input.extra }
  }
}
component "other" {}
profile "vault" {
  component "vault" {
    source = component.vault
    inputs = {
      token = "profile-token"
      extra = var.secret
    }
  }
}
`
	program := compileInline(t, secrets+`
host "inherit" { imports = [profile.vault] }
host "override" {
  imports = [profile.vault]
  component "vault" { inputs = { token = "host-token" } }
}
`)
	for name, token := range map[string]string{"inherit": "profile-token", "override": "host-token"} {
		component := compiledHost(t, program, name).Components[0]
		if component.InputValues["token"] != "<sensitive>" {
			t.Errorf("%s token input is not redacted: %v", name, component.InputValues["token"])
		}
		for path, content := range map[string]string{"/etc/token": token, "/etc/extra": "profile-secret"} {
			file := component.Files.Files[path]
			if !file.Sensitive || file.Content != content {
				t.Errorf("%s %s: sensitive = %v, content matches = %v", name, path, file.Sensitive, file.Content == content)
			}
		}
	}

	for name, host := range map[string]string{
		"conflict": `component "vault" { source = component.other }`,
		"before":   `component "vault" { inputs = { token = before(["host-token"]) } }`,
		"required": `component "vault" { inputs = { token = unset() } }`,
		"type":     `component "vault" { inputs = { token = ["host-token"] } }`,
	} {
		_, err := parseOrCompileInline(t, secrets+"host \"h\" {\n imports = [profile.vault]\n "+host+"\n}\n")
		if err == nil {
			t.Errorf("%s: compile succeeded, want an error", name)
			continue
		}
		for _, secret := range []string{"profile-token", "host-token", "profile-secret"} {
			if strings.Contains(err.Error(), secret) {
				t.Errorf("%s: error leaks %q: %v", name, secret, err)
			}
		}
	}
}

func TestCompileProfileComponentDeprecatedInputWarnsOnce(t *testing.T) {
	cfg := parseInline(t, `
component "agent" {
  input "old" {
    type       = string
    deprecated = "use new"
  }
}
profile "agent" {
  component "agent" {
    source = component.agent
    inputs = { old = "x" }
  }
}
host "h1" { imports = [profile.agent] }
host "h2" { imports = [profile.agent] }
`)
	warnings := []ir.Warning{}
	if _, err := CompileWithOptions(cfg, CompileOptions{Warnings: &warnings}); err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 1 {
		t.Fatalf("warnings = %v, want one", warnings)
	}
}

func TestCompileProfileComponentsExample(t *testing.T) {
	program, err := parseOrCompileFiles([]string{"../../../examples/profile-components.dbf.hcl"})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]map[string]string{}
	for _, host := range program.Hosts {
		got[host.Name] = mountSummary(host)
	}
	want := map[string]map[string]string{
		"server1": {"time_sync": "time_sync", "node_exporter": "node_exporter"},
		"server2": {"time_sync": "time_sync", "node_exporter": "node_exporter"},
		"server3": {"node_exporter": "node_exporter_minimal"},
	}
	if !reflect.DeepEqual(got, want) {
		data, _ := json.Marshal(got)
		t.Fatalf("mounts = %s", data)
	}
	for _, component := range compiledHost(t, program, "server2").Components {
		if component.Name == "node_exporter" &&
			(component.InputValues["listen_address"] != "192.0.2.10:9100" || component.InputValues["log_level"] != "warn") {
			t.Fatalf("server2 inputs = %v", component.InputValues)
		}
	}
}
