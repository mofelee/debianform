package engine

import (
	"context"
	"fmt"
	"testing"
)

// Moving unchanged mounts from a host to a profile keeps every address and
// digest, so neither resources nor on_change operations may be planned. The
// move also changes the mount order, which must not matter.
func TestMovingComponentMountsToProfileChangesNothing(t *testing.T) {
	const components = `
script "refresh" {
  mode = "once"
  run  = "true"
}
component "first" {
  input "token" {
    type      = string
    sensitive = true
  }
  files {
    file "/etc/first" {
      content   = input.token
      on_change = global.script.refresh
    }
  }
}
component "second" {
  script "local" { run = "true" }
  files {
    file "/etc/second" {
      content   = "second on ${target.name}"
      on_change = global.script.refresh
    }
    file "/etc/second-local" {
      content   = "local"
      on_change = script.local
    }
  }
}
`
	const mountFirst = `
  component "first" {
    source = component.first
    inputs = { token = "secret-token" }
  }
`
	const mountSecond = `  components = [component.second]
`
	host := func(body string) string { return fmt.Sprintf("host \"server1\" {\n%s}\n", body) }

	program, resourceGraph := fixtureProgramAndGraph(t, writeEngineConfig(t, components+host(mountFirst+mountSecond)))
	engine := Engine{Backend: NewMemoryBackend(), Provider: NewMemoryProvider()}
	if _, err := engine.Apply(context.Background(), program, resourceGraph, Options{}); err != nil {
		t.Fatal(err)
	}

	for name, config := range map[string]string{
		"all": "profile \"p\" {\n" + mountFirst + mountSecond + "}\n" + host("  imports = [profile.p]\n"),
		"one, reordered": "profile \"p\" {\n" + mountFirst + "}\n" +
			host("  imports = [profile.p]\n"+mountSecond),
		"nested": "profile \"q\" {\n" + mountSecond + "}\nprofile \"p\" {\n  imports = [profile.q]\n" + mountFirst + "}\n" +
			host("  imports = [profile.p]\n"),
	} {
		t.Run(name, func(t *testing.T) {
			program, resourceGraph := fixtureProgramAndGraph(t, writeEngineConfig(t, components+config))
			plan, err := engine.Plan(context.Background(), program, resourceGraph, Options{})
			if err != nil {
				t.Fatal(err)
			}
			summary := plan.Summary
			if summary.NoOp != 3 || summary.Create+summary.Update+summary.Delete != 0 || len(plan.Operations) != 0 {
				t.Fatalf("summary = %+v, operations = %v, want three no-ops", summary, plan.Operations)
			}
		})
	}
}
