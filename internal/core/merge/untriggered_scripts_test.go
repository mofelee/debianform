package merge

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/mofelee/debianform/internal/core/ir"
)

func TestCompileWarnsAboutUntriggeredComponentScripts(t *testing.T) {
	const never = `component "example" {
  script "never" {
    run     = "echo script-body"
    outputs = ["/etc/example.out"]
  }
}
`
	const neverWarning = `component.example.script["never"] is never triggered`

	tests := []struct {
		name   string
		config string
		host   string
		// want maps the line of each expected warning to its message.
		want map[int]string
	}{
		{
			name:   "outputs do not trigger",
			config: never + `host "h" { components = [component.example] }`,
			want:   map[int]string{2: neverWarning},
		},
		{
			name: "several hosts, mounts, and instances",
			config: never + `
profile "p" { components = [component.example] }
host "a" { imports = [profile.p] }
host "b" {
  imports = [profile.p]
  component "second" { source = component.example }
  component "each" {
    for_each = toset(["x", "y"])
    source   = component.example
  }
}`,
			want: map[int]string{2: neverWarning},
		},
		{
			name:   "not mounted",
			config: never + `host "h" {}`,
		},
		{
			name: "inherited mount removed",
			config: never + `
profile "p" { components = [component.example] }
host "h" {
  imports = [profile.p]
  component "example" { source = unset() }
}`,
		},
		{
			name: "for_each without instances",
			config: never + `
host "h" {
  component "example" {
    for_each = toset([])
    source   = component.example
  }
}`,
		},
		{
			name: "mounted only on a filtered host",
			config: never + `
host "a" { components = [component.example] }
host "b" {}`,
			host: "b",
		},
		{
			name: "on_change and post_reload",
			config: `component "example" {
  script "changed" { run = "true" }
  script "netdev" { run = "true" }
  script "network" { run = "true" }
  files {
    file "/etc/example" {
      content   = "x"
      on_change = script.changed
    }
  }
  systemd {
    networkd {
      netdev "wg0" {
        netdev = {
          Name = "wg0"
          Kind = "dummy"
        }
        activation { post_reload = script.netdev }
      }
      network "wg0" {
        match   = { Name = "wg0" }
        network = { DHCP = "no" }
        activation { post_reload = script.network }
      }
    }
  }
}
host "h" { components = [component.example] }`,
		},
		{
			name: "root scripts and scoped references",
			config: `script "unused" { run = "true" }
script "shared" { run = "true" }
script "reload" { run = "true" }
component "example" {
  script "reload" { run = "true" }
  files {
    file "/etc/global" {
      content   = "x"
      on_change = global.script.reload
    }
    file "/etc/shared" {
      content   = "x"
      on_change = script.shared
    }
  }
}
host "h" { components = [component.example] }`,
			want: map[int]string{5: `component.example.script["reload"] is never triggered`},
		},
		{
			// validate cannot evaluate this body without host facts.
			name: "body depends on runtime facts",
			config: `component "example" {
  script "used" { run = "true" }
  script "never" { run = "true" }
  files {
    file "/etc/example" {
      content   = target.platform.architecture
      on_change = script.used
    }
  }
}
host "h" { components = [component.example] }`,
			want: map[int]string{3: neverWarning},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg := parseInline(t, test.config)
			facts := map[string]ir.HostFacts{}
			for name := range cfg.Hosts {
				facts[name] = ir.HostFacts{System: ir.SystemFacts{Hostname: name, Architecture: "amd64", Codename: "trixie"}}
			}
			for mode, opts := range map[string]CompileOptions{
				"validate": {ValidateRuntimeTemplates: true},
				"plan":     {HostFacts: facts},
			} {
				warnings := []ir.Warning{}
				opts.Warnings = &warnings
				opts.HostFilter = test.host
				if _, err := CompileWithOptions(cfg, opts); err != nil {
					t.Fatalf("%s: %v", mode, err)
				}
				got := map[int]string{}
				for _, warning := range warnings {
					if filepath.Base(warning.Source.File) != "main.dbf.hcl" || warning.Hint == "" {
						t.Errorf("%s: warning = %+v, want the source file and a hint", mode, warning)
					}
					got[warning.Source.Line] = warning.Message
				}
				if len(warnings) != len(test.want) || (len(warnings) > 0 && !reflect.DeepEqual(got, test.want)) {
					t.Errorf("%s: warnings = %+v, want %v", mode, warnings, test.want)
				}
			}
		})
	}
}
