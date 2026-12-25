package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestUntriggeredScriptWarningOutput(t *testing.T) {
	file := filepath.Join(t.TempDir(), "main.dbf.hcl")
	writeTestFile(t, file, `component "example" {
  script "never" {
    run = "echo script-body"
  }
}
host "server1" { components = [component.example] }
host "server2" { components = [component.example] }
`)
	want := "warning: " + file + `:2: component.example.script["never"] is never triggered` + "\n" +
		"hint: reference it from files.file.on_change or networkd activation.post_reload\n"

	for _, args := range [][]string{
		{"validate"},
		{"plan", "--offline"},
		{"plan", "--offline", "--format", "json"},
	} {
		stdout, stderr := captureOutput(t, func() {
			if err := run(append(args, "-f", file)); err != nil {
				t.Fatalf("%v: %v", args, err)
			}
		})
		if stderr != want {
			t.Errorf("%v stderr = %q, want %q", args, stderr, want)
		}
		if strings.Contains(stdout, "never") || strings.Contains(stdout+stderr, "script-body") {
			t.Errorf("%v prints the warning on stdout or the script body:\n%s", args, stdout)
		}
		if args[len(args)-1] == "json" && !json.Valid([]byte(stdout)) {
			t.Errorf("stdout is not valid JSON:\n%s", stdout)
		}
	}
}
