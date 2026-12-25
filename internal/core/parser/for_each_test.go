package parser

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/zclconf/go-cty/cty"
)

func parseForEachMount(t *testing.T, prelude, body string) (ComponentInstance, error) {
	t.Helper()
	cfg, err := ParseFiles([]string{writeConfig(t, fmt.Sprintf(`host "h" {
  component "link" {
    source = component.link
    %s
  }
}
component "link" {}
%s
`, body, prelude))})
	if err != nil {
		return ComponentInstance{}, err
	}
	return cfg.Hosts["h"].Components[0], nil
}

func TestParseComponentForEachCollections(t *testing.T) {
	tests := []struct {
		name    string
		prelude string
		forEach string
		keys    []string
	}{
		{name: "object", forEach: `{ b = 1, a = "x" }`, keys: []string{"a", "b"}},
		{name: "map variable", prelude: `variable "links" {
  type    = map(number)
  default = { b = 1, a = 2 }
}`, forEach: `var.links`, keys: []string{"a", "b"}},
		{name: "set", forEach: `toset(["b", "a"])`, keys: []string{"a", "b"}},
		{name: "set in local", prelude: `locals { names = toset(["b", "a"]) }`, forEach: `local.names`, keys: []string{"a", "b"}},
		{name: "set variable", prelude: `variable "names" {
  type    = set(string)
  default = ["b", "a", "b"]
}`, forEach: `var.names`, keys: []string{"a", "b"}},
		{name: "for expression", forEach: `{ for name in ["a", "b"] : "${name}-1" => name }`, keys: []string{"a-1", "b-1"}},
		{name: "empty map", forEach: `{}`, keys: []string{}},
		{name: "empty set", forEach: `toset([])`, keys: []string{}},
		{name: "special characters", forEach: `{ "a.b/c \"d\"]" = 1, "é\n" = 2 }`, keys: []string{`a.b/c "d"]`, "é\n"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mount, err := parseForEachMount(t, tt.prelude, "for_each = "+tt.forEach)
			if err != nil {
				t.Fatal(err)
			}
			keys := []string{}
			for _, instance := range mount.ForEach.Instances {
				keys = append(keys, instance.Key)
				if instance.Mount != "link" || instance.Name != ComponentInstanceName("link", instance.Key) {
					t.Fatalf("instance = %#v", instance)
				}
			}
			if !reflect.DeepEqual(keys, tt.keys) {
				t.Fatalf("keys = %q, want %q", keys, tt.keys)
			}
		})
	}
}

func TestParseComponentForEachRejectsKeys(t *testing.T) {
	const secret = "not-a-real-key"
	const variables = `variable "secret" {
  type      = string
  sensitive = true
  default   = "` + secret + `"
}
variable "secret_map" {
  type      = map(string)
  sensitive = true
  default   = { "` + secret + `" = "x" }
}
variable "token" {
  type      = string
  ephemeral = true
  default   = "` + secret + `"
}
variable "token_map" {
  type      = map(string)
  ephemeral = true
  default   = { "` + secret + `" = "x" }
}
`
	for _, tt := range []struct{ name, forEach, want string }{
		{"empty key", `{ "" = 1 }`, "key must not be empty"},
		{"NUL", `{ "a\u0000" = 1 }`, "NUL"},
		{"sensitive map", `var.secret_map`, "must not be sensitive"},
		{"sensitive key", `{ (var.secret) = 1 }`, "must not be sensitive"},
		{"sensitive set", `toset([var.secret])`, "must not be sensitive"},
		{"sensitive list element", `["a", var.secret]`, "must not be sensitive"},
		{"ephemeral map", `var.token_map`, "must not be ephemeral"},
		{"ephemeral key", `{ (var.token) = 1 }`, "must not be ephemeral"},
		{"ephemeral list element", `["a", var.token]`, "must not be ephemeral"},
		{"ephemeral set", `toset([var.token])`, "ephemeral"},
		{"null", `null`, "must not be null"},
		{"string", `"a"`, "must be a map, an object, or a set of strings, got string"},
		{"number set", `[1]`, "every set element must be a non-null string"},
		{"null element", `[null]`, "every set element must be a non-null string"},
		{"duplicate", `["a", "a"]`, `duplicate key "a"`},
		{"unknown reference", `target.name`, "target"},
		{"each in for_each", `each.value`, "each"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseForEachMount(t, variables, "for_each = "+tt.forEach)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
			if !strings.Contains(err.Error(), `.dbf.hcl:4:host.h.component["link"].for_each: `) {
				t.Fatalf("error has no source location: %v", err)
			}
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("error leaks the key: %v", err)
			}
		})
	}
}

func TestForEachItemsRejectsUnknown(t *testing.T) {
	ctx := EvalContext{Variables: map[string]cty.Value{
		"whole": cty.UnknownVal(cty.Map(cty.String)),
		"set":   cty.SetVal([]cty.Value{cty.UnknownVal(cty.String)}),
		"items": cty.TupleVal([]cty.Value{cty.UnknownVal(cty.String)}),
	}}
	for name, value := range ctx.Variables {
		if _, err := forEachItems(value); err == nil || !strings.Contains(err.Error(), "must be known before planning") {
			t.Fatalf("%s: error = %v", name, err)
		}
	}
}

// Only the values are sensitive here, so the keys can be used. The marks must
// stay on exactly the values that carry them.
func TestParseComponentForEachSensitiveValues(t *testing.T) {
	const prelude = `variable "secret" {
  type      = string
  sensitive = true
  default   = "s"
}
locals {
  ports   = { a = 1, b = 2 }
  secrets = { a = { key = var.secret }, b = {} }
  literal = { a = { port = 1, key = var.secret }, b = { port = 2, key = "plain" } }
  merged  = merge(local.literal, {})
  built   = { for name, port in local.ports : name => merge({ port = port, key = "plain" }, local.secrets[name]) }
}
`
	for _, name := range []string{"literal", "merged", "built"} {
		t.Run(name, func(t *testing.T) {
			mount, err := parseForEachMount(t, prelude, "for_each = local."+name+"\n    inputs = { port = each.value.port, key = each.value.key, all = each.value }")
			if err != nil {
				t.Fatal(err)
			}
			for i, sensitive := range []bool{true, false} {
				inputs := mount.ForEach.Instances[i].Inputs
				if inputs["port"].ContainsSensitive() || inputs["key"].Sensitive != sensitive || inputs["all"].ContainsSensitive() != sensitive {
					t.Fatalf("instance %d inputs = %#v, want sensitive key %v", i, inputs, sensitive)
				}
			}
		})
	}

	// Outside for_each a computed collection stays sensitive as a whole.
	cfg, err := ParseFiles([]string{writeConfig(t, prelude)})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"merged", "built"} {
		value, err := cfg.Locals[name].ToCty()
		if err != nil {
			t.Fatal(err)
		}
		if !value.HasMark(SensitiveMark) {
			t.Fatalf("local.%s lost its sensitive mark", name)
		}
	}
}

func TestParseComponentForEachEach(t *testing.T) {
	mount, err := parseForEachMount(t, "", `for_each = toset(["a", "b"])
    staging_root = "/srv/${each.key}"
    inputs = { name = each.value }`)
	if err != nil {
		t.Fatal(err)
	}
	second := mount.ForEach.Instances[1]
	if second.StagingRoot != "/srv/b" || second.Inputs["name"].String != "b" {
		t.Fatalf("instance = %#v", second)
	}
	if want := `host.h.component["link"]["b"].inputs["name"]`; second.Inputs["name"].Source.Path != want {
		t.Fatalf("input source = %q, want %q", second.Inputs["name"].Source.Path, want)
	}

	if _, err := parseForEachMount(t, "", `inputs = { name = each.key }`); err == nil || !strings.Contains(err.Error(), "each") {
		t.Fatalf("each without for_each: error = %v", err)
	}
	if _, err := parseForEachMount(t, "", `for_each = { a = {} }
    inputs = { name = each.value.missing }`); err == nil || !strings.Contains(err.Error(), `component["link"]["a"].inputs`) {
		t.Fatalf("missing attribute: error = %v", err)
	}
}

func TestParseMovedForEachInstances(t *testing.T) {
	cfg, err := ParseFiles([]string{writeConfig(t, `
moved {
  from = component.link_a
  to   = component.link["a"]
}
moved {
  from = component.link["x.y \"z\""]
  to   = component.link["b"]
}
`)})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, move := range cfg.Moves {
		got[move.From] = move.To
	}
	want := map[string]string{"link_a": `link["a"]`, `link["x.y \"z\""]`: `link["b"]`}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("moves = %q, want %q", got, want)
	}

	for _, tt := range []struct{ endpoint, want string }{
		{`component.link[""]`, "moved.to key must not be empty"},
		{`component.link[0]`, "moved.to must be a static component.<name> traversal"},
		{`component.link[local.key]`, "moved.to must be a static component.<name> traversal"},
		{`component.link["a"].files`, "moved.to must be a static component.<name> traversal"},
		{`component.link["a"]["b"]`, "moved.to must be a static component.<name> traversal"},
		{`component.old`, "component.old cannot move to itself"},
	} {
		_, err := ParseFiles([]string{writeConfig(t, "locals { key = \"a\" }\nmoved {\n  from = component.old\n  to = "+tt.endpoint+"\n}\n")})
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Fatalf("%s: error = %v, want %q", tt.endpoint, err, tt.want)
		}
	}
}
