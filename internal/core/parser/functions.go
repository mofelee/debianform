package parser

import (
	"errors"
	"fmt"
	"maps"
	"math/big"
	"net/netip"
	"regexp"
	"regexp/syntax"
	"strings"

	"github.com/hashicorp/hcl/v2/ext/tryfunc"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
	"github.com/zclconf/go-cty/cty/function"
	"github.com/zclconf/go-cty/cty/function/stdlib"
)

// Every function registered here must be deterministic, must keep the marks of
// its arguments on the result, and must not repeat argument values in errors,
// because an argument can be sensitive. Leaving AllowMarked unset makes cty
// carry the marks over.

// sharedFunctions are available in ordinary expressions, in templatefile()
// templates, and in validation conditions.
func sharedFunctions() map[string]function.Function {
	return map[string]function.Function{
		"cidrhost":    cidrHostFunc,
		"cidrnetmask": cidrNetmaskFunc,
		"cidrsubnet":  cidrSubnetFunc,
		"concat":      stdlib.ConcatFunc,
		"contains":    containsFunc,
		"distinct":    stdlib.DistinctFunc,
		"flatten":     stdlib.FlattenFunc,
		"format":      stdlib.FormatFunc,
		"join":        stdlib.JoinFunc,
		"keys":        stdlib.KeysFunc,
		"length":      lengthFunc,
		"merge":       stdlib.MergeFunc,
		"replace":     replaceFunc,
		"sort":        stdlib.SortFunc,
		"split":       stdlib.SplitFunc,
		"trimspace":   stdlib.TrimSpaceFunc,
		"values":      stdlib.ValuesFunc,
	}
}

// templateFunctions adds the ordinary functions that do not read files, so a
// template cannot load other files or render itself recursively.
func templateFunctions() map[string]function.Function {
	functions := sharedFunctions()
	functions["jsonencode"] = jsonencodeFunction()
	functions["toset"] = tosetFunction()
	return functions
}

func expressionFunctions(moduleDir string) map[string]function.Function {
	functions := templateFunctions()
	functions["file"] = fileFunction(moduleDir)
	functions["templatefile"] = templatefileFunction(moduleDir)
	return functions
}

// ValidationFunctions returns the functions available in variable and component
// input validation conditions. Its toset() is more lenient than the one in
// ordinary expressions: it converts entries to strings and drops duplicates.
func ValidationFunctions() map[string]function.Function {
	functions := sharedFunctions()
	maps.Copy(functions, map[string]function.Function{
		"alltrue":    boolCollectionFunction("alltrue", true),
		"anytrue":    boolCollectionFunction("anytrue", false),
		"can":        tryfunc.CanFunc,
		"endswith":   stringPredicateFunction("suffix", strings.HasSuffix),
		"regex":      stdlib.RegexFunc,
		"startswith": stringPredicateFunction("prefix", strings.HasPrefix),
		"tobool":     stdlib.MakeToFunc(cty.Bool),
		"tonumber":   stdlib.MakeToFunc(cty.Number),
		"toset":      validationToSetFunction(),
		"tostring":   stdlib.MakeToFunc(cty.String),
	})
	return functions
}

// AssertionFunctions returns the functions available in assert conditions.
func AssertionFunctions() map[string]function.Function {
	return map[string]function.Function{"contains": containsFunc}
}

func stringPredicateFunction(param string, match func(string, string) bool) function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{
			{Name: "str", Type: cty.String},
			{Name: param, Type: cty.String},
		},
		Type: function.StaticReturnType(cty.Bool),
		Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
			return cty.BoolVal(match(args[0].AsString(), args[1].AsString())), nil
		},
	})
}

func boolCollectionFunction(name string, all bool) function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{
			{Name: "collection", Type: cty.DynamicPseudoType},
		},
		Type: function.StaticReturnType(cty.Bool),
		Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
			collection := args[0]
			if !collection.IsKnown() || collection.IsNull() {
				return cty.NilVal, fmt.Errorf("%s() collection must be known and non-null", name)
			}
			if !isSequence(collection.Type()) {
				return cty.NilVal, fmt.Errorf("%s() collection must be a list, tuple, or set", name)
			}
			for it := collection.ElementIterator(); it.Next(); {
				_, item := it.Element()
				if !item.IsKnown() || item.IsNull() || !item.Type().Equals(cty.Bool) {
					return cty.NilVal, fmt.Errorf("%s() entries must be booleans", name)
				}
				if item.True() != all {
					return cty.BoolVal(!all), nil
				}
			}
			return cty.BoolVal(all), nil
		},
	})
}

var containsFunc = function.New(&function.Spec{
	Params: []function.Parameter{
		{Name: "collection", Type: cty.DynamicPseudoType},
		{Name: "value", Type: cty.DynamicPseudoType},
	},
	Type: function.StaticReturnType(cty.Bool),
	Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
		collection, needle := args[0], args[1]
		if !collection.IsKnown() || collection.IsNull() {
			return cty.NilVal, fmt.Errorf("contains() collection must be known and non-null")
		}
		if !isSequence(collection.Type()) {
			return cty.NilVal, fmt.Errorf("contains() collection must be a list, tuple, or set")
		}
		for it := collection.ElementIterator(); it.Next(); {
			_, item := it.Element()
			if item.RawEquals(needle) {
				return cty.BoolVal(true), nil
			}
		}
		return cty.BoolVal(false), nil
	},
})

// lengthFunc follows Terraform: unlike the cty function it also accepts objects,
// which is what DebianForm maps are during evaluation, and strings.
var lengthFunc = function.New(&function.Spec{
	Params: []function.Parameter{
		// Marks on elements do not affect the length, so only marks on the
		// value itself are kept.
		{Name: "value", Type: cty.DynamicPseudoType, AllowMarked: true},
	},
	Type: func(args []cty.Value) (cty.Type, error) {
		ty := args[0].Type()
		if !isSequence(ty) && !ty.IsMapType() && !ty.IsObjectType() && !ty.Equals(cty.String) {
			return cty.NilType, function.NewArgErrorf(0, "must be a list, tuple, set, map, object, or string")
		}
		return cty.Number, nil
	},
	Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
		value, marks := args[0].Unmark()
		switch ty := value.Type(); {
		case ty.Equals(cty.String):
			length, err := stdlib.Strlen(value)
			return length.WithMarks(marks), err
		case ty.IsObjectType():
			return cty.NumberIntVal(int64(len(ty.AttributeTypes()))).WithMarks(marks), nil
		default:
			return value.Length().WithMarks(marks), nil
		}
	},
})

func validationToSetFunction() function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{
			{Name: "value", Type: cty.DynamicPseudoType},
		},
		Type: function.StaticReturnType(cty.Set(cty.String)),
		Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
			value := args[0]
			if !value.IsKnown() || value.IsNull() {
				return cty.NilVal, fmt.Errorf("toset() argument must be known and non-null")
			}
			if !isSequence(value.Type()) {
				return cty.NilVal, fmt.Errorf("toset() argument must be a list, tuple, or set")
			}
			out := []cty.Value{}
			for it := value.ElementIterator(); it.Next(); {
				_, item := it.Element()
				if !item.IsKnown() || item.IsNull() {
					return cty.NilVal, fmt.Errorf("toset() entries must be known and non-null")
				}
				converted, err := convert.Convert(item, cty.String)
				if err != nil {
					return cty.NilVal, fmt.Errorf("toset() entries must be convertible to string: %w", err)
				}
				out = append(out, converted)
			}
			if len(out) == 0 {
				return cty.SetValEmpty(cty.String), nil
			}
			return cty.SetVal(out), nil
		},
	})
}

func isSequence(ty cty.Type) bool {
	return ty.IsTupleType() || ty.IsListType() || ty.IsSetType()
}

// replaceFunc follows Terraform: a substring wrapped in slashes is a regular
// expression, and anything else is literal text.
var replaceFunc = function.New(&function.Spec{
	Params: []function.Parameter{
		{Name: "str", Type: cty.String},
		{Name: "substr", Type: cty.String},
		{Name: "replace", Type: cty.String},
	},
	Type: function.StaticReturnType(cty.String),
	Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
		str, substr, replacement := args[0].AsString(), args[1].AsString(), args[2].AsString()
		if len(substr) < 2 || !strings.HasPrefix(substr, "/") || !strings.HasSuffix(substr, "/") {
			return cty.StringVal(strings.ReplaceAll(str, substr, replacement)), nil
		}
		re, err := regexp.Compile(substr[1 : len(substr)-1])
		if err != nil {
			reason := "syntax error"
			var syntaxErr *syntax.Error
			if errors.As(err, &syntaxErr) {
				reason = syntaxErr.Code.String()
			}
			return cty.NilVal, function.NewArgErrorf(1, "invalid regular expression: %s", reason)
		}
		return cty.StringVal(re.ReplaceAllString(str, replacement)), nil
	},
})

var cidrHostFunc = function.New(&function.Spec{
	Params: []function.Parameter{
		{Name: "prefix", Type: cty.String},
		{Name: "hostnum", Type: cty.Number},
	},
	Type: function.StaticReturnType(cty.String),
	Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
		prefix, err := cidrPrefixArg(args, 0)
		if err != nil {
			return cty.NilVal, err
		}
		host, err := wholeNumberArg(args, 1)
		if err != nil {
			return cty.NilVal, err
		}
		size := powerOfTwo(prefix.Addr().BitLen() - prefix.Bits())
		if host.Sign() < 0 {
			// Negative numbers count back from the end of the range.
			host.Add(host, size)
		}
		if host.Sign() < 0 || host.Cmp(size) >= 0 {
			return cty.NilVal, function.NewArgErrorf(1, "the prefix does not have enough addresses for this host number")
		}
		return cty.StringVal(addToAddr(prefix.Addr(), host).String()), nil
	},
})

var cidrNetmaskFunc = function.New(&function.Spec{
	Params: []function.Parameter{
		{Name: "prefix", Type: cty.String},
	},
	Type: function.StaticReturnType(cty.String),
	Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
		prefix, err := cidrPrefixArg(args, 0)
		if err != nil {
			return cty.NilVal, err
		}
		bits := prefix.Addr().BitLen()
		mask := new(big.Int).Sub(powerOfTwo(bits), powerOfTwo(bits-prefix.Bits()))
		return cty.StringVal(addrFromInt(mask, bits).String()), nil
	},
})

var cidrSubnetFunc = function.New(&function.Spec{
	Params: []function.Parameter{
		{Name: "prefix", Type: cty.String},
		{Name: "newbits", Type: cty.Number},
		{Name: "netnum", Type: cty.Number},
	},
	Type: function.StaticReturnType(cty.String),
	Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
		prefix, err := cidrPrefixArg(args, 0)
		if err != nil {
			return cty.NilVal, err
		}
		newBits, err := wholeNumberArg(args, 1)
		if err != nil {
			return cty.NilVal, err
		}
		subnet, err := wholeNumberArg(args, 2)
		if err != nil {
			return cty.NilVal, err
		}
		hostBits := prefix.Addr().BitLen() - prefix.Bits()
		if newBits.Sign() < 0 {
			return cty.NilVal, function.NewArgErrorf(1, "must not be negative")
		}
		if newBits.Cmp(big.NewInt(int64(hostBits))) > 0 {
			return cty.NilVal, function.NewArgErrorf(1, "the prefix does not have enough address bits for this extension")
		}
		added := int(newBits.Int64())
		if subnet.Sign() < 0 || subnet.Cmp(powerOfTwo(added)) >= 0 {
			return cty.NilVal, function.NewArgErrorf(2, "the new bits cannot hold this subnet number")
		}
		subnet.Lsh(subnet, uint(hostBits-added))
		addr := addToAddr(prefix.Addr(), subnet)
		return cty.StringVal(netip.PrefixFrom(addr, prefix.Bits()+added).String()), nil
	},
})

// cidrPrefixArg parses a prefix and clears its host bits.
func cidrPrefixArg(args []cty.Value, index int) (netip.Prefix, error) {
	prefix, err := netip.ParsePrefix(args[index].AsString())
	if err != nil {
		return netip.Prefix{}, function.NewArgErrorf(index, "must be an IPv4 or IPv6 prefix in CIDR notation, such as 192.0.2.0/24 or 2001:db8::/64")
	}
	return prefix.Masked(), nil
}

func wholeNumberArg(args []cty.Value, index int) (*big.Int, error) {
	number := args[index].AsBigFloat()
	if !number.IsInt() {
		return nil, function.NewArgErrorf(index, "must be a whole number")
	}
	out, _ := number.Int(nil)
	return out, nil
}

func powerOfTwo(exponent int) *big.Int {
	return new(big.Int).Lsh(big.NewInt(1), uint(exponent))
}

func addToAddr(addr netip.Addr, offset *big.Int) netip.Addr {
	sum := new(big.Int).SetBytes(addr.AsSlice())
	return addrFromInt(sum.Add(sum, offset), addr.BitLen())
}

func addrFromInt(value *big.Int, bits int) netip.Addr {
	addr, _ := netip.AddrFromSlice(value.FillBytes(make([]byte, bits/8)))
	return addr
}
