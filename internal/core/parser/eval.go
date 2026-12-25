package parser

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/mofelee/debianform/internal/core/ir"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
	"github.com/zclconf/go-cty/cty/function"
)

type EvalContext struct {
	ModuleDir                         string
	Locals                            map[string]Value
	Variables                         map[string]cty.Value
	RestrictVariableDefaultReferences bool
	// elementMarks keeps sensitive marks of locals on the elements that carry
	// them, so that for_each can tell sensitive keys from sensitive values.
	elementMarks bool
}

func evalValue(expr hcl.Expression, ctx EvalContext, source ir.SourceRef) (Value, error) {
	if call, ok := expr.(*hclsyntax.FunctionCallExpr); ok {
		switch call.Name {
		case string(ModifierUnset):
			if len(call.Args) != 0 {
				return Value{}, fmt.Errorf("%s:%d: unset() takes no arguments", source.File, source.Line)
			}
			value := NullValue(source)
			value.Modifier = ModifierUnset
			return value, nil
		case string(ModifierForce), string(ModifierBefore), string(ModifierAfter):
			if len(call.Args) != 1 {
				return Value{}, fmt.Errorf("%s:%d: %s() takes exactly one argument", source.File, source.Line, call.Name)
			}
			value, err := evalValue(call.Args[0], ctx, source)
			if err != nil {
				return Value{}, err
			}
			value.Modifier = Modifier(call.Name)
			value.Source = source
			return value, nil
		}
	}

	if items, diags := hcl.ExprList(expr); !diags.HasErrors() {
		values := make([]Value, 0, len(items))
		for i, item := range items {
			itemSource := source
			itemSource.Line = item.Range().Start.Line
			itemSource.Path = fmt.Sprintf("%s[%d]", source.Path, i)
			value, err := evalValue(item, ctx, itemSource)
			if err != nil {
				return Value{}, err
			}
			values = append(values, value)
		}
		return Value{Kind: KindList, List: values, Source: source}, nil
	}

	if pairs, diags := hcl.ExprMap(expr); !diags.HasErrors() {
		evalCtx, err := hclEvalContext(ctx)
		if err != nil {
			return Value{}, err
		}
		values := make(map[string]Value, len(pairs))
		for _, pair := range pairs {
			keyValue, diags := pair.Key.Value(evalCtx)
			if diags.HasErrors() {
				return Value{}, fmt.Errorf("%s:%d: map key: %s", source.File, pair.Key.Range().Start.Line, diags.Error())
			}
			if containsMark(keyValue, EphemeralMark) {
				return Value{}, fmt.Errorf("%s:%d: map key cannot use ephemeral values", source.File, pair.Key.Range().Start.Line)
			}
			if keyValue.IsMarked() {
				return Value{}, fmt.Errorf("%s:%d: map key cannot use sensitive values", source.File, pair.Key.Range().Start.Line)
			}
			keyValue, err = convert.Convert(keyValue, cty.String)
			if err != nil {
				return Value{}, fmt.Errorf("%s:%d: map key must be a string: %w", source.File, pair.Key.Range().Start.Line, err)
			}
			key := keyValue.AsString()
			itemSource := source
			itemSource.Line = pair.Value.Range().Start.Line
			itemSource.Path = fmt.Sprintf("%s[%q]", source.Path, key)
			value, err := evalValue(pair.Value, ctx, itemSource)
			if err != nil {
				return Value{}, err
			}
			values[key] = value
		}
		return MapValue(values, source), nil
	}

	if err := RemovedSystemPlatformAliasError(expr, source); err != nil {
		return Value{}, err
	}

	value, err := evalCty(expr, ctx)
	if err != nil {
		return Value{}, err
	}
	return ctyToValue(value, source)
}

func evalCty(expr hcl.Expression, ctx EvalContext) (cty.Value, error) {
	evalCtx, err := hclEvalContext(ctx)
	if err != nil {
		return cty.NilVal, err
	}
	value, diags := expr.Value(evalCtx)
	if diags.HasErrors() {
		return cty.NilVal, fmt.Errorf("%s", diags.Error())
	}
	return value, nil
}

func RemovedSystemPlatformAliasError(expr hcl.Expression, source ir.SourceRef) error {
	for _, traversal := range expr.Variables() {
		legacy, replacement, ok := removedSystemPlatformAlias(traversal)
		if !ok {
			continue
		}
		rng := traversal.SourceRange()
		line := source.Line
		if rng.Start.Line != 0 {
			line = rng.Start.Line
		}
		file := source.File
		if rng.Filename != "" {
			file = rng.Filename
		}
		return fmt.Errorf("%s:%d:%s: %s is no longer supported; use %s", file, line, source.Path, legacy, replacement)
	}
	return nil
}

func removedSystemPlatformAlias(traversal hcl.Traversal) (string, string, bool) {
	if len(traversal) < 3 {
		return "", "", false
	}
	root, ok := traversal[0].(hcl.TraverseRoot)
	if !ok || (root.Name != "target" && root.Name != "self") {
		return "", "", false
	}
	first, ok := traversal[1].(hcl.TraverseAttr)
	if !ok || first.Name != "system" {
		return "", "", false
	}
	second, ok := traversal[2].(hcl.TraverseAttr)
	if !ok || (second.Name != "architecture" && second.Name != "codename") {
		return "", "", false
	}
	legacy := root.Name + ".system." + second.Name
	replacement := root.Name + ".platform." + second.Name
	return legacy, replacement, true
}

func hclEvalContext(ctx EvalContext) (*hcl.EvalContext, error) {
	vars := map[string]cty.Value{
		"path": cty.ObjectVal(map[string]cty.Value{
			"module": cty.StringVal(ctx.ModuleDir),
		}),
		"local": cty.EmptyObjectVal,
	}

	if len(ctx.Locals) > 0 {
		localValues := make(map[string]cty.Value, len(ctx.Locals))
		for name, value := range ctx.Locals {
			converted, err := value.markedCty(ctx.elementMarks)
			if err != nil {
				return nil, fmt.Errorf("local.%s: %w", name, err)
			}
			localValues[name] = converted
		}
		vars["local"] = cty.ObjectVal(localValues)
	}
	for name, value := range ctx.Variables {
		vars[name] = value
	}

	return &hcl.EvalContext{
		Variables: vars,
		Functions: expressionFunctions(ctx.ModuleDir),
	}, nil
}

func jsonencodeFunction() function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{
			{Name: "value", Type: cty.DynamicPseudoType, AllowNull: true, AllowMarked: true},
		},
		Type: function.StaticReturnType(cty.String),
		Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
			if err := rejectEphemeralCollectionKeys(args[0]); err != nil {
				return cty.NilVal, err
			}
			redacted := args[0].ContainsMarked()
			value, err := ctyJSONValue(args[0])
			if err != nil {
				return cty.NilVal, err
			}
			data, err := json.Marshal(value)
			if err != nil {
				return cty.NilVal, err
			}
			out := cty.StringVal(string(data))
			if redacted {
				out = out.Mark(SensitiveMark)
			}
			if containsMark(args[0], EphemeralMark) {
				out = out.Mark(EphemeralMark)
			}
			return out, nil
		},
	})
}

func rejectEphemeralCollectionKeys(value cty.Value) error {
	if !value.HasMark(EphemeralMark) {
		return nil
	}
	ty := value.Type()
	switch {
	case ty.IsObjectType() || ty.IsMapType():
		return fmt.Errorf("map key cannot use ephemeral values")
	case ty.IsSetType():
		return fmt.Errorf("set element cannot use ephemeral values")
	default:
		return nil
	}
}

func ctyJSONValue(value cty.Value) (any, error) {
	value, _ = value.UnmarkDeep()
	if !value.IsKnown() {
		return nil, fmt.Errorf("jsonencode() argument must be known")
	}
	if value.IsNull() {
		return nil, nil
	}
	ty := value.Type()
	switch {
	case ty.Equals(cty.String):
		return value.AsString(), nil
	case ty.Equals(cty.Bool):
		return value.True(), nil
	case ty.Equals(cty.Number):
		return json.Number(value.AsBigFloat().Text('g', -1)), nil
	case ty.IsTupleType() || ty.IsListType() || ty.IsSetType():
		out := []any{}
		it := value.ElementIterator()
		for it.Next() {
			_, item := it.Element()
			converted, err := ctyJSONValue(item)
			if err != nil {
				return nil, err
			}
			out = append(out, converted)
		}
		return out, nil
	case ty.IsObjectType() || ty.IsMapType():
		out := map[string]any{}
		it := value.ElementIterator()
		for it.Next() {
			key, item := it.Element()
			converted, err := ctyJSONValue(item)
			if err != nil {
				return nil, err
			}
			out[key.AsString()] = converted
		}
		return out, nil
	default:
		return nil, fmt.Errorf("jsonencode() unsupported value type %s", ty.FriendlyName())
	}
}

func ctyToValue(value cty.Value, source ir.SourceRef) (Value, error) {
	if err := rejectEphemeralCollectionKeys(value); err != nil {
		return Value{}, fmt.Errorf("%s:%d:%s: %w", source.File, source.Line, source.Path, err)
	}
	return markedCtyToValue(value, source, false, false)
}

// markedCtyToValue records marks on the elements that carry them, because
// consumers such as component inputs read collection elements separately. A mark
// on a collection also applies to all its elements. A collection is Sensitive if
// anything in it is marked, but Ephemeral only if it is marked as a whole: that
// would make its keys ephemeral, which later references reject.
func markedCtyToValue(value cty.Value, source ir.SourceRef, parentSensitive, parentEphemeral bool) (Value, error) {
	elementsSensitive := parentSensitive || value.IsMarked()
	sensitive := elementsSensitive || value.ContainsMarked()
	ephemeral := parentEphemeral || value.HasMark(EphemeralMark)
	value, _ = value.Unmark()
	if !value.IsKnown() {
		return Value{}, fmt.Errorf("%s:%d: unknown values are not supported", source.File, source.Line)
	}
	if value.IsNull() {
		out := NullValue(source)
		out.Sensitive = sensitive
		out.Ephemeral = ephemeral
		return out, nil
	}

	ty := value.Type()
	switch {
	case ty.Equals(cty.String):
		return Value{Kind: KindString, String: value.AsString(), Source: source, Sensitive: sensitive, Ephemeral: ephemeral}, nil
	case ty.Equals(cty.Bool):
		return Value{Kind: KindBool, Bool: value.True(), Source: source, Sensitive: sensitive, Ephemeral: ephemeral}, nil
	case ty.Equals(cty.Number):
		return Value{Kind: KindNumber, Number: value.AsBigFloat().Text('g', -1), Source: source, Sensitive: sensitive, Ephemeral: ephemeral}, nil
	case ty.IsTupleType() || ty.IsListType() || ty.IsSetType():
		out := []Value{}
		it := value.ElementIterator()
		i := 0
		for it.Next() {
			_, item := it.Element()
			itemSource := source
			itemSource.Path = fmt.Sprintf("%s[%d]", source.Path, i)
			converted, err := markedCtyToValue(item, itemSource, elementsSensitive, ephemeral)
			if err != nil {
				return Value{}, err
			}
			out = append(out, converted)
			i++
		}
		return Value{Kind: KindList, List: out, Source: source, Sensitive: sensitive, Ephemeral: ephemeral, sensitiveByElements: sensitive && !elementsSensitive}, nil
	case ty.IsObjectType() || ty.IsMapType():
		out := map[string]Value{}
		it := value.ElementIterator()
		for it.Next() {
			key, item := it.Element()
			itemSource := source
			itemSource.Path = fmt.Sprintf("%s[%q]", source.Path, key.AsString())
			converted, err := markedCtyToValue(item, itemSource, elementsSensitive, ephemeral)
			if err != nil {
				return Value{}, err
			}
			out[key.AsString()] = converted
		}
		converted := MapValue(out, source)
		converted.Sensitive = sensitive
		converted.sensitiveByElements = sensitive && !elementsSensitive
		converted.Ephemeral = ephemeral
		return converted, nil
	default:
		return Value{}, fmt.Errorf("%s:%d: unsupported value type %s", source.File, source.Line, ty.FriendlyName())
	}
}

func containsMark(value cty.Value, mark string) bool {
	if value.HasMark(mark) {
		return true
	}
	_, marks := value.UnmarkDeep()
	_, ok := marks[mark]
	return ok
}

func fileFunction(moduleDir string) function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{
			{Name: "path", Type: cty.String},
		},
		Type: function.StaticReturnType(cty.String),
		Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
			path := args[0].AsString()
			if path == "" {
				return cty.NilVal, fmt.Errorf("file() argument must be a non-empty string")
			}
			if !filepath.IsAbs(path) {
				path = filepath.Join(moduleDir, path)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return cty.NilVal, err
			}
			return cty.StringVal(string(data)), nil
		},
	})
}

func templatefileFunction(moduleDir string) function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{
			{Name: "path", Type: cty.String},
			{Name: "vars", Type: cty.DynamicPseudoType},
		},
		Type: function.StaticReturnType(cty.String),
		Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
			path := args[0].AsString()
			if path == "" {
				return cty.NilVal, fmt.Errorf("templatefile() path argument must be a non-empty string")
			}
			if !filepath.IsAbs(path) {
				path = filepath.Join(moduleDir, path)
			}

			varsArg := args[1]
			if varsArg.IsNull() {
				return cty.NilVal, fmt.Errorf("templatefile() vars argument must not be null")
			}
			vt := varsArg.Type()
			if !vt.IsObjectType() && !vt.IsMapType() {
				return cty.NilVal, fmt.Errorf("templatefile() vars argument must be an object or map")
			}
			variables := map[string]cty.Value{}
			it := varsArg.ElementIterator()
			for it.Next() {
				key, value := it.Element()
				variables[key.AsString()] = value
			}

			data, err := os.ReadFile(path)
			if err != nil {
				return cty.NilVal, err
			}

			expr, diags := hclsyntax.ParseTemplate(data, path, hcl.Pos{Line: 1, Column: 1})
			if diags.HasErrors() {
				return cty.NilVal, fmt.Errorf("templatefile() parse %s: %s", path, diags.Error())
			}
			rendered, diags := expr.Value(&hcl.EvalContext{
				Variables: variables,
				Functions: templateFunctions(),
			})
			if diags.HasErrors() {
				return cty.NilVal, fmt.Errorf("templatefile() render %s: %s", path, diags.Error())
			}
			rendered, err = convert.Convert(rendered, cty.String)
			if err != nil {
				return cty.NilVal, fmt.Errorf("templatefile() %s: %w", path, err)
			}
			return rendered, nil
		},
	})
}

func tosetFunction() function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{
			{Name: "value", Type: cty.DynamicPseudoType},
		},
		Type: function.StaticReturnType(cty.Set(cty.String)),
		Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
			raw := args[0]
			value, _ := args[0].UnmarkDeep()
			if !value.IsKnown() {
				return cty.NilVal, fmt.Errorf("toset() argument must be known")
			}
			if value.IsNull() {
				return cty.NilVal, fmt.Errorf("toset() argument must not be null")
			}

			ty := value.Type()
			if !ty.IsTupleType() && !ty.IsListType() && !ty.IsSetType() {
				return cty.NilVal, fmt.Errorf("toset() argument must be a list, tuple, or set of strings")
			}
			if containsMark(raw, EphemeralMark) {
				return cty.NilVal, fmt.Errorf("set element cannot use ephemeral values")
			}

			seen := map[string]struct{}{}
			out := []cty.Value{}
			it := value.ElementIterator()
			for it.Next() {
				_, item := it.Element()
				item, _ = item.UnmarkDeep()
				if !item.IsKnown() {
					return cty.NilVal, fmt.Errorf("toset() entries must be known")
				}
				if item.IsNull() || !item.Type().Equals(cty.String) {
					return cty.NilVal, fmt.Errorf("toset() entries must be non-empty strings")
				}
				key := item.AsString()
				if key == "" {
					return cty.NilVal, fmt.Errorf("toset() entries must be non-empty strings")
				}
				if _, exists := seen[key]; exists {
					return cty.NilVal, fmt.Errorf("toset() duplicate entry %q", key)
				}
				seen[key] = struct{}{}
				out = append(out, cty.StringVal(key))
			}

			if len(out) == 0 {
				return cty.SetValEmpty(cty.String), nil
			}
			return cty.SetVal(out), nil
		},
	})
}
