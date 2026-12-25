package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mofelee/debianform/internal/core/testassert"
)

func TestComponentForEachPlanOutput(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "main.dbf.hcl")
	htmlPath := filepath.Join(dir, "plan.html")
	writeTestFile(t, file, `
variable "token" {
  type      = string
  sensitive = true
}
locals {
  links = merge({ "b" = { token = "plain" } }, { "a <x>" = { token = var.token } })
}
component "link" {
  input "name" { type = string }
  input "token" { type = string }
  files {
    file "config" {
      path    = "/etc/link-${input.name}"
      content = "token=${input.token}"
    }
  }
}
host "h" {
  component "link" {
    for_each = local.links
    source   = component.link
    inputs   = { name = each.key == "b" ? "b" : "a", token = each.value.token }
  }
}
`)
	output := func(args ...string) string {
		stdout, stderr := captureOutput(t, func() {
			if err := run(append([]string{"plan", "-f", file, "--offline", "-var", "token=" + testassert.SensitiveVariableCLIValue}, args...)); err != nil {
				t.Fatal(err)
			}
		})
		testassert.NoSecretLeak(t, strings.Join(args, " "), stdout+stderr)
		return stdout
	}

	var plan struct {
		Changes []struct {
			Address string `json:"address"`
		} `json:"changes"`
	}
	stdout := output("--format", "json")
	if err := json.Unmarshal([]byte(stdout), &plan); err != nil {
		t.Fatal(err)
	}
	want := []string{
		`host.h.components.link["a <x>"].files.file["/etc/link-a"]`,
		`host.h.components.link["b"].files.file["/etc/link-b"]`,
	}
	if len(plan.Changes) != len(want) {
		t.Fatalf("changes = %+v, want %q", plan.Changes, want)
	}
	for i, change := range plan.Changes {
		if change.Address != want[i] {
			t.Fatalf("address = %s, want %s", change.Address, want[i])
		}
	}
	// The other instance has no sensitive value and stays readable.
	if !strings.Contains(stdout, "token=plain") {
		t.Fatalf("plan redacts the non-sensitive instance:\n%s", stdout)
	}

	output("--html", htmlPath)
	html, err := os.ReadFile(htmlPath)
	if err != nil {
		t.Fatal(err)
	}
	testassert.NoSecretLeak(t, "html", string(html))
	if strings.Contains(string(html), "<x>") {
		t.Fatal("HTML plan does not escape the instance key")
	}
}
