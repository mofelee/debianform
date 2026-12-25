package merge

import (
	"reflect"
	"strings"
	"testing"
)

func instanceNames(t *testing.T, content, host string) []string {
	t.Helper()
	names := []string{}
	for _, component := range compiledHost(t, compileInline(t, content), host).Components {
		names = append(names, component.Name)
	}
	return names
}

const forEachComponents = `
component "link" {
  input "name" { type = string }
  input "mtu" {
    type    = number
    default = 1500
  }
  files {
    file "config" {
      path    = "/etc/${input.name}"
      content = "${target.name} ${input.mtu}"
    }
  }
}
component "other" {}
`

func TestCompileComponentForEach(t *testing.T) {
	const config = forEachComponents + `
host "h" {
  component "last" { source = component.other }
  component "link" {
    for_each = { b = { mtu = 2 }, "a.1" = { mtu = 1 } }
    source   = component.link
    inputs   = { name = each.key, mtu = each.value.mtu }
  }
  component "first" { source = component.other }
}
`
	host := compiledHost(t, compileInline(t, config), "h")
	want := []string{"last", `link["a.1"]`, `link["b"]`, "first"}
	link := host.Components[1]
	if link.Mount != "link" || link.InstanceKey != "a.1" || link.Files.Files["/etc/a.1"].Content != "h 1" {
		t.Fatalf("instance = %#v", link)
	}
	if other := host.Components[0]; other.Mount != "" || other.InstanceKey != "" {
		t.Fatalf("mount without for_each = %#v", other)
	}

	for range 20 {
		if got := instanceNames(t, config, "h"); !reflect.DeepEqual(got, want) {
			t.Fatalf("instances = %q, want %q", got, want)
		}
	}
}

func TestCompileComponentForEachErrors(t *testing.T) {
	for _, tt := range []struct{ name, body, want string }{
		{"path conflict", `component "link" {
    for_each = toset(["a", "b"])
    source   = component.link
    inputs   = { name = "same" }
  }`, `path "/etc/same" conflicts with file declared at`},
		{"conflict with a plain mount", `component "link" {
    for_each = toset(["a"])
    source   = component.link
    inputs   = { name = each.key }
  }
  component "plain" {
    source = component.link
    inputs = { name = "a" }
  }`, `path "/etc/a" conflicts with file declared at`},
		{"duplicate mount", `component "link" {
    for_each = toset(["a"])
    source   = component.other
  }
  component "link" { source = component.other }`, `duplicate component instance "link"`},
		{"missing input", `component "link" {
    for_each = toset(["a"])
    source   = component.link
  }`, `component["link"]["a"]: component.link input "name" is required`},
		{"unknown component without instances", `component "link" {
    for_each = {}
    source   = component.missing
  }`, "unknown component.missing"},
		{"no source", `component "link" { for_each = {} }`, "source is required"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseOrCompileInline(t, forEachComponents+"host \"h\" {\n  "+tt.body+"\n}\n")
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestCompileProfileComponentForEach(t *testing.T) {
	const profiles = forEachComponents + `
profile "links" {
  component "link" {
    for_each = { a = 1, b = 2 }
    source   = component.link
    inputs   = { name = each.key, mtu = each.value }
  }
}
profile "one" { imports = [profile.links] }
profile "two" { imports = [profile.links] }
profile "none" {
  component "link" {
    for_each = {}
    source   = component.link
  }
}
`
	for _, tt := range []struct {
		name, body string
		want       map[string]string
		err        string
	}{
		{name: "inherited", body: `imports = [profile.links]`,
			want: map[string]string{`link["a"]`: "h 1", `link["b"]`: "h 2"}},
		{name: "imported twice", body: `imports = [profile.one, profile.two]`,
			want: map[string]string{`link["a"]`: "h 1", `link["b"]`: "h 2"}},
		{name: "override applies to every instance", body: `imports = [profile.links]
  component "link" { inputs = { mtu = 9 } }`,
			want: map[string]string{`link["a"]`: "h 9", `link["b"]`: "h 9"}},
		{name: "override without instances", body: `imports = [profile.none]
  component "link" { inputs = { mtu = 9 } }`, want: map[string]string{}},
		{name: "remove", body: `imports = [profile.links]
  component "link" { source = unset() }`, want: map[string]string{}},
		{name: "replace", body: `imports = [profile.links]
  component "link" {
    for_each = toset(["c"])
    source   = force(component.link)
    inputs   = { name = each.key }
  }`, want: map[string]string{`link["c"]`: "h 1500"}},
		{name: "replace without for_each", body: `imports = [profile.links]
  component "link" {
    source = force(component.link)
    inputs = { name = "c" }
  }`, want: map[string]string{"link": "h 1500"}},
		{name: "change collection", body: `imports = [profile.links]
  component "link" { for_each = { c = 3 } }`, err: "for_each cannot be added to or changed on component instance \"link\""},
		{name: "change collection and source", body: `imports = [profile.links]
  component "link" {
    for_each = {}
    source   = component.other
  }`, err: "use source = force(component.other)"},
		{name: "different source", body: `imports = [profile.links]
  component "link" { source = component.other }`, err: "use source = force(component.other)"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			program, err := parseOrCompileInline(t, profiles+"host \"h\" {\n  "+tt.body+"\n}\n")
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("error = %v, want %q", err, tt.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]string{}
			for _, component := range compiledHost(t, program, "h").Components {
				for _, file := range component.Files.Files {
					got[component.Name] = file.Content
				}
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("instances = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestComponentForEachExample(t *testing.T) {
	program, err := parseOrCompileFiles([]string{"../../../examples/component-for-each.dbf.hcl"})
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, component := range compiledHost(t, program, "server1").Components {
		names = append(names, component.Name)
	}
	if want := []string{`proxy["api"]`, `proxy["web"]`}; !reflect.DeepEqual(names, want) {
		t.Fatalf("instances = %q, want %q", names, want)
	}
}
