package parser

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/mofelee/debianform/internal/core/ir"
	"github.com/zclconf/go-cty/cty"
)

func evalTestExpression(t *testing.T, src string, variables map[string]cty.Value) (Value, error) {
	t.Helper()

	expr, diags := hclsyntax.ParseExpression([]byte(src), "test.dbf.hcl", hcl.Pos{Line: 7, Column: 1})
	if diags.HasErrors() {
		t.Fatalf("parse %s: %s", src, diags.Error())
	}
	return evalValue(expr, EvalContext{Variables: variables}, ir.SourceRef{File: "test.dbf.hcl", Line: 7, Path: "test"})
}

func TestSharedFunctionResults(t *testing.T) {
	for _, tt := range []struct{ expr, want string }{
		{`merge({ a = 1, b = 1 }, { b = "x" })`, `{"a":1,"b":"x"}`},
		{`merge({ a = [1] }, null)`, `{"a":[1]}`},
		{`merge()`, `{}`},
		{`concat(["a"], [1, true], [])`, `["a",1,true]`},
		{`concat(split(",", "a,b"), ["c"])`, `["a","b","c"]`},
		{`length(["a", null])`, `2`},
		{`length({ a = 1 })`, `1`},
		{`length({})`, `0`},
		{`length([])`, `0`},
		{`length("añb")`, `3`},
		{`contains(["a", "b"], "b")`, `true`},
		{`contains([1], "1")`, `false`},
		{`keys({ b = 1, a = 2 })`, `["a","b"]`},
		{`values({ b = 1, a = "x" })`, `["x",1]`},
		{`flatten([["a"], [["b"], []], "c"])`, `["a","b","c"]`},
		{`distinct(["b", "a", "b"])`, `["b","a"]`},
		{`distinct([])`, `[]`},
		{`sort(["b", "a", "10", "9"])`, `["10","9","a","b"]`},
		{`sort([])`, `[]`},
		{`sort(toset(["b", "a"]))`, `["a","b"]`},
		{`join(", ", ["a", 1], [true])`, `"a, 1, true"`},
		{`join(",", [])`, `""`},
		{`split(",", "a,,b")`, `["a","","b"]`},
		{`split(",", "")`, `[""]`},
		{`format("%s-%03d-%v", "a", 7, [1])`, `"a-007-[1]"`},
		{`replace("a.b.c", ".", "-")`, `"a-b-c"`},
		{`replace("/etc/x", "/", "_")`, `"_etc_x"`},
		{`replace("v1.22", "/v([0-9]+)/", "r$1")`, `"r1.22"`},
		{`trimspace("  a b\n")`, `"a b"`},

		{`cidrhost("192.0.2.0/31", 0)`, `"192.0.2.0"`},
		{`cidrhost("192.0.2.0/31", 1)`, `"192.0.2.1"`},
		{`cidrhost("192.0.2.77/24", 5)`, `"192.0.2.5"`},
		{`cidrhost("192.0.2.0/24", -1)`, `"192.0.2.255"`},
		{`cidrhost("192.0.2.0/24", -256)`, `"192.0.2.0"`},
		{`cidrhost("192.0.2.9/32", 0)`, `"192.0.2.9"`},
		{`cidrhost("0.0.0.0/0", 4294967295)`, `"255.255.255.255"`},
		{`cidrhost("2001:db8::/127", 0)`, `"2001:db8::"`},
		{`cidrhost("2001:db8::/127", 1)`, `"2001:db8::1"`},
		{`cidrhost("2001:db8::1/128", 0)`, `"2001:db8::1"`},
		{`cidrhost("2001:db8::/64", -1)`, `"2001:db8::ffff:ffff:ffff:ffff"`},
		{`cidrhost("2001:db8::/64", 18446744073709551615)`, `"2001:db8::ffff:ffff:ffff:ffff"`},
		{`cidrnetmask("192.0.2.0/31")`, `"255.255.255.254"`},
		{`cidrnetmask("0.0.0.0/0")`, `"0.0.0.0"`},
		{`cidrnetmask("192.0.2.1/32")`, `"255.255.255.255"`},
		{`cidrnetmask("2001:db8::/127")`, `"ffff:ffff:ffff:ffff:ffff:ffff:ffff:fffe"`},
		{`cidrnetmask("2001:db8::/32")`, `"ffff:ffff::"`},
		{`cidrsubnet("10.0.0.0/8", 8, 2)`, `"10.2.0.0/16"`},
		{`cidrsubnet("192.0.2.0/24", 7, 127)`, `"192.0.2.254/31"`},
		{`cidrsubnet("192.0.2.0/24", 0, 0)`, `"192.0.2.0/24"`},
		{`cidrsubnet("0.0.0.0/0", 32, 1)`, `"0.0.0.1/32"`},
		{`cidrsubnet("2001:db8::/48", 16, 10)`, `"2001:db8:0:a::/64"`},
		{`cidrsubnet("2001:db8::/48", 79, 1)`, `"2001:db8::2/127"`},
	} {
		t.Run(tt.expr, func(t *testing.T) {
			got, err := evalTestExpression(t, "jsonencode("+tt.expr+")", nil)
			if err != nil {
				t.Fatal(err)
			}
			if got.String != tt.want {
				t.Fatalf("got %s, want %s", got.String, tt.want)
			}
			if _, err := evalTestExpression(t, tt.expr, nil); err != nil {
				t.Fatalf("result does not convert to a configuration value: %v", err)
			}
		})
	}
}

func TestSharedFunctionErrorsHaveSourceLocation(t *testing.T) {
	for _, tt := range []struct{ expr, want string }{
		{`merge({}, "x")`, "arguments must be maps or objects"},
		{`concat(["a"], "b")`, "all arguments must be lists or tuples"},
		{`length(1)`, "must be a list, tuple, set, map, object, or string"},
		{`contains({ a = 1 }, 1)`, "must be a list, tuple, or set"},
		{`keys(["a"])`, "must have map or object type"},
		{`values("a")`, "requires a map"},
		{`flatten("a")`, "can only flatten lists, sets and tuples"},
		{`distinct("a")`, "list of dynamic required"},
		{`sort([null])`, "null string cannot be sorted"},
		{`join(",")`, "at least one list is required"},
		{`join(",", [null])`, "cannot concatenate null values"},
		{`split(",")`, "Not enough function arguments"},
		{`format("%d", "x")`, "a number is required"},
		{`replace("a", "/(/", "b")`, "invalid regular expression"},
		{`trimspace([])`, "string required"},
		{`trimspace(null)`, "argument must not be null"},
		{`cidrhost("192.0.2.0", 1)`, "CIDR notation"},
		{`cidrhost("192.0.2.0/31", 2)`, "does not have enough addresses"},
		{`cidrhost("192.0.2.0/31", -3)`, "does not have enough addresses"},
		{`cidrhost("2001:db8::/127", 2)`, "does not have enough addresses"},
		{`cidrhost("192.0.2.0/24", 1.5)`, "must be a whole number"},
		{`cidrhost("192.0.2.0/24", "x")`, "a number is required"},
		{`cidrnetmask("x/24")`, "CIDR notation"},
		{`cidrsubnet("192.0.2.0/24", 9, 0)`, "enough address bits"},
		{`cidrsubnet("2001:db8::/127", 2, 0)`, "enough address bits"},
		{`cidrsubnet("192.0.2.0/24", 1, 2)`, "cannot hold this subnet number"},
		{`cidrsubnet("192.0.2.0/24", 1, -1)`, "cannot hold this subnet number"},
		{`cidrsubnet("192.0.2.0/24", -1, 0)`, "must not be negative"},
		{`cidrsubnet("192.0.2.0/24", 100000000000000000000, 0)`, "enough address bits"},
	} {
		t.Run(tt.expr, func(t *testing.T) {
			_, err := evalTestExpression(t, tt.expr, nil)
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strings.Contains(err.Error(), tt.want) || !strings.Contains(err.Error(), "test.dbf.hcl:7") {
				t.Fatalf("error = %v, want %q at test.dbf.hcl:7", err, tt.want)
			}
		})
	}
}

// Each expression makes var.v reach the result of one shared function.
var markedFunctionCalls = map[string][]string{
	"cidrhost":    {`cidrhost(var.prefix, 1)`, `cidrhost("192.0.2.0/24", var.number)`},
	"cidrnetmask": {`cidrnetmask(var.prefix)`},
	"cidrsubnet":  {`cidrsubnet(var.prefix, 1, 1)`, `cidrsubnet("192.0.2.0/24", var.number, 1)`, `cidrsubnet("192.0.2.0/24", 4, var.number)`},
	"concat":      {`concat(["a"], [var.string])`, `concat(["a"], var.list)`, `concat(split(",", var.string), split(",", "a"))`},
	"contains":    {`contains([var.string], "a")`, `contains(["a"], var.string)`},
	"distinct":    {`distinct([var.string, "a"])`, `distinct(var.list)`},
	"flatten":     {`flatten([["a"], [var.string]])`, `flatten([var.list])`},
	"format":      {`format("%s", var.string)`, `format(var.string)`, `format("%v", [var.string])`},
	"join":        {`join(var.string, ["a", "b"])`, `join(",", [var.string])`, `join(",", ["a"], var.list)`},
	"keys":        {`keys(var.map)[0]`},
	"length":      {`length(var.list)`, `length(var.map)`, `length(var.string)`},
	"merge":       {`merge({ a = "x" }, { b = var.string })`, `merge({ a = "x" }, var.map).a`},
	"replace":     {`replace(var.string, "a", "b")`, `replace("a", var.string, "b")`, `replace("a", "a", var.string)`},
	"sort":        {`sort([var.string, "a"])`, `sort(var.list)`},
	"split":       {`split(",", var.string)`, `split(var.string, "a")`},
	"trimspace":   {`trimspace(var.string)`},
	"values":      {`values({ a = var.string })`, `values(var.map)`},
}

func TestSharedFunctionsKeepMarks(t *testing.T) {
	for name := range sharedFunctions() {
		if len(markedFunctionCalls[name]) == 0 {
			t.Errorf("no mark test for %s()", name)
		}
	}
	for name, calls := range markedFunctionCalls {
		for _, call := range calls {
			for _, mark := range []string{SensitiveMark, EphemeralMark} {
				t.Run(name+"/"+call+"/"+mark, func(t *testing.T) {
					got, err := evalTestExpression(t, call, map[string]cty.Value{"var": cty.ObjectVal(map[string]cty.Value{
						"string": cty.StringVal("secret").Mark(mark),
						"prefix": cty.StringVal("192.0.2.0/24").Mark(mark),
						"number": cty.NumberIntVal(3).Mark(mark),
						"list":   cty.TupleVal([]cty.Value{cty.StringVal("secret")}).Mark(mark),
						"map":    cty.ObjectVal(map[string]cty.Value{"secret": cty.StringVal("x")}).Mark(mark),
					})})
					if err != nil {
						t.Fatal(err)
					}
					if !got.ContainsSensitive() {
						t.Fatalf("%s result is not sensitive: %#v", call, got)
					}
					if got.ContainsEphemeral() != (mark == EphemeralMark) {
						t.Fatalf("%s ephemeral = %v: %#v", call, got.ContainsEphemeral(), got)
					}
				})
			}
		}
	}
}

func TestFunctionResultKeepsMarksOnElements(t *testing.T) {
	variables := map[string]cty.Value{"var": cty.ObjectVal(map[string]cty.Value{
		"token": cty.StringVal("secret").Mark(EphemeralMark),
		"list": cty.TupleVal([]cty.Value{
			cty.ObjectVal(map[string]cty.Value{"token": cty.StringVal("secret")}),
		}).Mark(EphemeralMark),
	})}
	merged, err := evalTestExpression(t, `merge({ public = "a" }, { token = var.token })`, variables)
	if err != nil {
		t.Fatal(err)
	}
	if token := merged.Map["token"]; !token.Sensitive || !token.Ephemeral {
		t.Fatalf("token lost its marks: %#v", token)
	}
	if public := merged.Map["public"]; public.Sensitive || public.Ephemeral {
		t.Fatalf("public element gained marks: %#v", public)
	}
	if !merged.Sensitive {
		t.Fatal("collection with a sensitive element is not sensitive")
	}
	// The keys are not ephemeral, so the result can be stored in a local and used again.
	stored, err := merged.ToCty()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := evalTestExpression(t, `merge(var.stored, {})`, map[string]cty.Value{
		"var": cty.ObjectVal(map[string]cty.Value{"stored": stored}),
	}); err != nil {
		t.Fatal(err)
	}

	list, err := evalTestExpression(t, `var.list`, variables)
	if err != nil {
		t.Fatal(err)
	}
	if token := list.List[0].Map["token"]; !token.Sensitive || !token.Ephemeral {
		t.Fatalf("nested token did not inherit the marks of its list: %#v", token)
	}
}

func TestFunctionErrorsDoNotRevealArguments(t *testing.T) {
	for _, call := range []string{
		`cidrhost(var.v, 1)`,
		`cidrnetmask(var.v)`,
		`cidrsubnet(var.v, 1, 1)`,
		`replace("a", "/(${var.v}/", "b")`,
		`format("%d", var.v)`,
		`merge({}, var.v)`,
		`cidrhost("192.0.2.0/24", 73219)`,
		`cidrsubnet("192.0.2.0/24", 73219, 1)`,
		`cidrsubnet("192.0.2.0/24", 1, 73219)`,
		`{ (var.v) = 1 }`,
	} {
		_, err := evalTestExpression(t, call, map[string]cty.Value{"var": cty.ObjectVal(map[string]cty.Value{
			"v": cty.StringVal("hidden-argument").Mark(SensitiveMark),
		})})
		if err == nil {
			t.Fatalf("%s: expected an error", call)
		}
		if strings.Contains(err.Error(), "hidden-argument") || strings.Contains(err.Error(), "73219") {
			t.Fatalf("%s: error reveals the argument: %v", call, err)
		}
	}
}

func TestSharedFunctionsInTemplates(t *testing.T) {
	file := writeConfig(t, `
locals {
  rendered = templatefile("peers.tmpl", { prefix = "2001:db8::/127", names = ["b", "a"] })
}

host "server1" {
}
`)
	template := `${join(",", sort(names))} ${cidrhost(prefix, 1)} ${jsonencode(names)}`
	if err := os.WriteFile(filepath.Join(filepath.Dir(file), "peers.tmpl"), []byte(template), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := ParseFiles([]string{file})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := cfg.Locals["rendered"].String, `a,b 2001:db8::1 ["b","a"]`; got != want {
		t.Fatalf("rendered = %q, want %q", got, want)
	}

	for _, call := range []string{`file("x")`, `templatefile("x", {})`} {
		if err := os.WriteFile(filepath.Join(filepath.Dir(file), "peers.tmpl"), []byte("${"+call+"}"), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := ParseFiles([]string{file}); err == nil || !strings.Contains(err.Error(), "There is no function named") {
			t.Fatalf("template %s error = %v, want an unknown function", call, err)
		}
	}
}

func TestSharedFunctionsInVariableValidation(t *testing.T) {
	config := func(address string) string {
		return fmt.Sprintf(`
variable "address" {
  type    = string
  default = %q

  validation {
    condition     = contains([cidrhost("192.0.2.0/31", 0), cidrhost("192.0.2.0/31", 1)], trimspace(var.address))
    error_message = "address must be in the link prefix."
  }
}

host "server1" {
}
`, address)
	}
	if _, err := ParseFiles([]string{writeConfig(t, config("192.0.2.1"))}); err != nil {
		t.Fatal(err)
	}
	_, err := ParseFiles([]string{writeConfig(t, config("192.0.2.2"))})
	if err == nil || !strings.Contains(err.Error(), "address must be in the link prefix.") {
		t.Fatalf("error = %v, want the validation message", err)
	}
}
