package parser

import (
	"errors"
	"fmt"
	"maps"
	"sort"
	"strconv"
	"strings"

	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/mofelee/debianform/internal/core/ir"
	"github.com/zclconf/go-cty/cty"
)

// ComponentForEach is the expansion of a component mount that declares for_each.
type ComponentForEach struct {
	Source ir.SourceRef
	// Instances is sorted by key.
	Instances []ComponentInstance
}

// ComponentInstanceName returns the name of the instance that a for_each mount
// creates for a key. It is the form used in resource addresses and in moved.
func ComponentInstanceName(mount, key string) string {
	return mount + "[" + strconv.Quote(key) + "]"
}

func parseComponentForEach(file string, attr *hclsyntax.Attribute, block *hclsyntax.Block, mount ComponentInstance, ctx EvalContext) (*ComponentForEach, error) {
	source := ir.SourceRef{File: file, Line: attr.NameRange.Start.Line, Path: mount.Source.Path + ".for_each"}
	forEachCtx := ctx
	forEachCtx.elementMarks = true
	collection, err := evalCty(attr.Expr, forEachCtx)
	if err == nil {
		var items map[string]cty.Value
		if items, err = forEachItems(collection); err == nil {
			return expandComponentForEach(file, source, items, block, mount, ctx)
		}
	}
	return nil, fmt.Errorf("%s:%d:%s: %w", source.File, source.Line, source.Path, err)
}

func expandComponentForEach(file string, source ir.SourceRef, items map[string]cty.Value, block *hclsyntax.Block, mount ComponentInstance, ctx EvalContext) (*ComponentForEach, error) {
	keys := make([]string, 0, len(items))
	for key := range items {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	forEach := &ComponentForEach{Source: source, Instances: make([]ComponentInstance, 0, len(keys))}
	for _, key := range keys {
		instance := mount
		instance.Name = ComponentInstanceName(mount.Name, key)
		instance.Mount = mount.Name
		instance.Key = key
		instance.Inputs = map[string]Value{}
		instance.Source.Path += "[" + strconv.Quote(key) + "]"

		instanceCtx := ctx
		instanceCtx.Variables = maps.Clone(ctx.Variables)
		if instanceCtx.Variables == nil {
			instanceCtx.Variables = map[string]cty.Value{}
		}
		instanceCtx.Variables["each"] = cty.ObjectVal(map[string]cty.Value{
			"key":   cty.StringVal(key),
			"value": items[key],
		})
		instance, err := parseComponentInstanceValues(file, block, instance, instanceCtx)
		if err != nil {
			return nil, err
		}
		forEach.Instances = append(forEach.Instances, instance)
	}
	return forEach, nil
}

// forEachItems returns the values by key. Lists of distinct strings are accepted
// like sets, because locals and variables hold sets as lists.
func forEachItems(collection cty.Value) (map[string]cty.Value, error) {
	ty := collection.Type()
	isMap := ty.IsObjectType() || ty.IsMapType()
	if collection.HasMark(EphemeralMark) || !isMap && containsMark(collection, EphemeralMark) {
		return nil, errors.New("for_each keys must not be ephemeral")
	}
	if collection.IsMarked() || !isMap && collection.ContainsMarked() {
		return nil, errors.New("for_each keys must not be sensitive; use a map with non-sensitive keys and sensitive values")
	}
	if !collection.IsKnown() {
		return nil, errors.New("for_each must be known before planning")
	}
	if collection.IsNull() {
		return nil, errors.New("for_each must not be null")
	}
	if !isMap && !isSequence(ty) {
		return nil, fmt.Errorf("for_each must be a map, an object, or a set of strings, got %s", ty.FriendlyName())
	}

	items := map[string]cty.Value{}
	for it := collection.ElementIterator(); it.Next(); {
		keyValue, value := it.Element()
		if !isMap {
			keyValue = value
		}
		if !keyValue.IsKnown() {
			return nil, errors.New("for_each keys must be known before planning")
		}
		if keyValue.IsNull() || keyValue.Type() != cty.String {
			return nil, errors.New("for_each must be a map, an object, or a set of strings; every set element must be a non-null string")
		}
		key := keyValue.AsString()
		if err := validateForEachKey(key); err != nil {
			return nil, fmt.Errorf("for_each %w", err)
		}
		if _, exists := items[key]; exists {
			return nil, fmt.Errorf("for_each contains duplicate key %q", key)
		}
		items[key] = value
	}
	return items, nil
}

func validateForEachKey(key string) error {
	if key == "" {
		return errors.New("key must not be empty")
	}
	if strings.ContainsRune(key, 0) {
		// A NUL cannot be passed to scripts in the environment.
		return fmt.Errorf("key %q must not contain a NUL character", key)
	}
	return nil
}
