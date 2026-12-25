package graph

import "testing"

const forEachHookComponent = `
component "hook" {
  input "name" { type = string }
  script "file" { run = "true" }
  script "reload" { run = "true" }
  files {
    file "config" {
      path      = "/etc/${input.name}"
      content   = "x"
      on_change = script.file
    }
  }
  systemd {
    networkd {
      network "link" {
        path = "/etc/systemd/network/${input.name}.network"
        content = "[Match]\nName=${input.name}\n"
        activation { post_reload = script.reload }
      }
    }
  }
}
`

func TestForEachScriptPayload(t *testing.T) {
	resourceGraph := compileGraphInline(t, forEachHookComponent+`
host "h" {
  component "hook" {
    for_each = toset(["a.b", "c"])
    source   = component.hook
    inputs   = { name = each.key }
  }
}
`)
	for _, key := range []string{"a.b", "c"} {
		for _, script := range []string{"file", "reload"} {
			address := `host.h.components.hook["` + key + `"].script["` + script + `"]`
			operation := operationFor(resourceGraph, address)
			if operation == nil {
				t.Fatalf("missing operation %s", address)
			}
			payload := operation.ScriptPayload
			if payload.ComponentMount != "hook" || payload.ComponentKey != key || payload.ComponentName != `hook["`+key+`"]` {
				t.Fatalf("%s payload = %#v", address, payload)
			}
		}
	}
}
