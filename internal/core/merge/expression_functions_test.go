package merge

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/mofelee/debianform/internal/core/testassert"
)

func TestFunctionsInLocalsFieldsAndComponentInputs(t *testing.T) {
	program := compileInline(t, `
locals {
  modules = concat(["dummy"], ["tcp_bbr"])
  link    = "192.0.2.0/31"
}

component "peer" {
  input "peer" { type = string }
  input "labels" { type = map(string) }

  files {
    file "/etc/peer.conf" {
      content = format("%s %s", input.peer, join(",", values(input.labels)))
    }
  }
}

host "server1" {
  kernel {
    modules = distinct(concat(local.modules, ["dummy"]))
  }

  component "peer" {
    source = component.peer
    inputs = merge({ peer = cidrhost(local.link, 1) }, { labels = merge({ a = "x" }, { b = "y" }) })
  }
}
`)
	host := program.Hosts[0]
	var modules []string
	for _, module := range host.Kernel.Modules {
		modules = append(modules, module.Name)
	}
	if got := strings.Join(modules, ","); got != "dummy,tcp_bbr" {
		t.Fatalf("modules = %q", got)
	}
	if got := host.Components[0].Files.Files["/etc/peer.conf"].Content; got != "192.0.2.1 x,y" {
		t.Fatalf("content = %q", got)
	}
}

func TestFunctionErrorInResourceFieldHasSourceLocation(t *testing.T) {
	_, err := parseOrCompileInline(t, `
host "server1" {
  files {
    file "/etc/peer.conf" {
      content = cidrhost("192.0.2.0/31", 2)
    }
  }
}
`)
	if err == nil || !strings.Contains(err.Error(), "main.dbf.hcl:4") || !strings.Contains(err.Error(), "does not have enough addresses") {
		t.Fatalf("error = %v, want the location of the content field", err)
	}
}

func TestMergedComponentInputsKeepMarks(t *testing.T) {
	const direct = `merge({ public = "visible" }, { token = var.token }, { runtime = var.runtime })`
	for _, tt := range []struct {
		name, inputs string
		wantPublic   any
	}{
		{name: "direct", inputs: direct, wantPublic: "visible"},
		// A sensitive collection stored in a local is sensitive as a whole.
		{name: "through local", inputs: `merge(local.inputs, {})`, wantPublic: "<sensitive>"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			program := compileInline(t, `
variable "token" {
  type      = string
  default   = "not-a-real-variable-secret"
  sensitive = true
}

variable "runtime" {
  type      = string
  default   = "not-a-real-ephemeral-token"
  sensitive = true
  ephemeral = true
}

locals {
  inputs = `+direct+`
}

component "app" {
  input "public" { type = string }
  input "token" { type = string }
  input "runtime" { type = string }

  files {
    file "/etc/token" {
      content = input.token
    }
    file "/etc/runtime" {
      content         = input.runtime
      content_version = "1"
    }
  }
}

host "server1" {
  component "app" {
    source = component.app
    inputs = `+tt.inputs+`
  }
}
`)
			component := program.Hosts[0].Components[0]
			if !component.Files.Files["/etc/token"].Sensitive {
				t.Fatal("/etc/token is not sensitive")
			}
			if !component.Files.Files["/etc/runtime"].ContentWriteOnly {
				t.Fatal("/etc/runtime is not write-only")
			}
			if got := component.InputValues["public"]; got != tt.wantPublic {
				t.Fatalf("public input value = %v, want %v", got, tt.wantPublic)
			}
			data, err := json.Marshal(program)
			if err != nil {
				t.Fatal(err)
			}
			testassert.NoSecretLeak(t, "HostSpec JSON", string(data))
		})
	}
}
