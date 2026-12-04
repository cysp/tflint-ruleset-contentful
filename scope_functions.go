package main

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/ext/tryfunc"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/terraform-linters/tflint-plugin-sdk/hclext"
	tfmarks "github.com/terraform-linters/tflint-plugin-sdk/terraform/lang/marks"
	"github.com/terraform-linters/tflint-plugin-sdk/tflint"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
	"github.com/zclconf/go-cty/cty/function"
	"github.com/zclconf/go-cty/cty/function/stdlib"
)

// The host supplies opaque Terraform functions through the expanded attribute.
// These cty/HCL functions can also run against an overridden declaration or
// a public sibling of a marked value, where the host cannot bind the attribute.
var pureFunctions = func() map[string]function.Function {
	f := map[string]function.Function{
		// Terraform counts Unicode graphemes in strings and elements in collections.
		"length": function.New(&function.Spec{
			Params: stdlib.LengthFunc.Params(),
			Type:   function.StaticReturnType(cty.Number),
			Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
				v := args[0]
				switch ty := v.Type(); {
				case ty == cty.DynamicPseudoType:
					return cty.UnknownVal(cty.Number).RefineNotNull().WithMarks(v.Marks()), nil
				case ty == cty.String:
					return stdlib.Strlen(v)
				case ty.IsObjectType():
					return cty.NumberIntVal(int64(len(ty.AttributeTypes()))).WithMarks(v.Marks()), nil
				default:
					return stdlib.Length(v)
				}
			},
		}),
		"startswith": function.New(&function.Spec{
			Params:       []function.Parameter{{Name: "string", Type: cty.String, AllowUnknown: true}, {Name: "prefix", Type: cty.String}},
			Type:         function.StaticReturnType(cty.Bool),
			RefineResult: (*cty.RefinementBuilder).NotNull,
			Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
				word, prefix := args[0], args[1].AsString()
				// cty exposes the entire known string or the known leading
				// bytes of an unknown string. TFLint can use either.
				known := word.Range().StringPrefix()
				if !word.IsKnown() && len(known) < len(prefix) {
					return cty.UnknownVal(cty.Bool), nil
				}
				return cty.BoolVal(strings.HasPrefix(known, prefix)), nil
			},
		}),
		"sensitive": function.New(&function.Spec{
			Params: []function.Parameter{{Name: "value", Type: cty.DynamicPseudoType, AllowMarked: true, AllowUnknown: true, AllowNull: true, AllowDynamicType: true}},
			Type:   func(args []cty.Value) (cty.Type, error) { return args[0].Type(), nil },
			Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
				return cty.UnknownVal(args[0].Type()).WithMarks(args[0].Marks()).Mark(tfmarks.Sensitive), nil
			},
		}),
		"replace": function.New(&function.Spec{
			Params: stdlib.ReplaceFunc.Params(), Type: function.StaticReturnType(cty.String),
			Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
				pattern := args[1].AsString()
				if len(pattern) >= 2 && pattern[0] == '/' && pattern[len(pattern)-1] == '/' {
					return stdlib.RegexReplace(args[0], cty.StringVal(pattern[1:len(pattern)-1]), args[2])
				}
				return stdlib.Replace(args[0], args[1], args[2])
			},
		}),
		"abs":             stdlib.AbsoluteFunc,
		"ceil":            stdlib.CeilFunc,
		"chomp":           stdlib.ChompFunc,
		"coalescelist":    stdlib.CoalesceListFunc,
		"compact":         stdlib.CompactFunc,
		"concat":          stdlib.ConcatFunc,
		"contains":        stdlib.ContainsFunc,
		"csvdecode":       stdlib.CSVDecodeFunc,
		"distinct":        stdlib.DistinctFunc,
		"element":         stdlib.ElementFunc,
		"chunklist":       stdlib.ChunklistFunc,
		"flatten":         stdlib.FlattenFunc,
		"floor":           stdlib.FloorFunc,
		"format":          stdlib.FormatFunc,
		"formatdate":      stdlib.FormatDateFunc,
		"formatlist":      stdlib.FormatListFunc,
		"indent":          stdlib.IndentFunc,
		"join":            stdlib.JoinFunc,
		"jsondecode":      stdlib.JSONDecodeFunc,
		"jsonencode":      stdlib.JSONEncodeFunc,
		"keys":            stdlib.KeysFunc,
		"lower":           stdlib.LowerFunc,
		"max":             stdlib.MaxFunc,
		"merge":           stdlib.MergeFunc,
		"min":             stdlib.MinFunc,
		"parseint":        stdlib.ParseIntFunc,
		"range":           stdlib.RangeFunc,
		"regex":           stdlib.RegexFunc,
		"regexall":        stdlib.RegexAllFunc,
		"reverse":         stdlib.ReverseListFunc,
		"setintersection": stdlib.SetIntersectionFunc,
		"setproduct":      stdlib.SetProductFunc,
		"setsubtract":     stdlib.SetSubtractFunc,
		"setunion":        stdlib.SetUnionFunc,
		"signum":          stdlib.SignumFunc,
		"slice":           stdlib.SliceFunc,
		"sort":            stdlib.SortFunc,
		"split":           stdlib.SplitFunc,
		"strrev":          stdlib.ReverseFunc,
		"substr":          stdlib.SubstrFunc,
		"timeadd":         stdlib.TimeAddFunc,
		"title":           stdlib.TitleFunc,
		"trim":            stdlib.TrimFunc,
		"trimprefix":      stdlib.TrimPrefixFunc,
		"trimspace":       stdlib.TrimSpaceFunc,
		"trimsuffix":      stdlib.TrimSuffixFunc,
		"upper":           stdlib.UpperFunc,
		"values":          stdlib.ValuesFunc,
		"zipmap":          stdlib.ZipmapFunc,
		"try":             tryfunc.TryFunc,
		"can":             tryfunc.CanFunc,
		"tostring":        stdlib.MakeToFunc(cty.String),
		"tonumber":        stdlib.MakeToFunc(cty.Number),
		"tobool":          stdlib.MakeToFunc(cty.Bool),
		"tolist":          collectionToFunc(cty.List(cty.DynamicPseudoType)),
		"toset":           collectionToFunc(cty.Set(cty.DynamicPseudoType)),
		"tomap":           collectionToFunc(cty.Map(cty.DynamicPseudoType)),
	}
	for k, v := range maps.Clone(f) {
		f["core::"+k] = v
	}
	return f
}()

// Terraform lets cty convert marked elements in place. MakeToFunc otherwise
// collects their marks and applies them to the entire return value.
func collectionToFunc(target cty.Type) function.Function {
	conversion := stdlib.MakeToFunc(target)
	params := conversion.Params()
	params[0].AllowMarked = true
	params[0].AllowUnknown = true
	return function.New(&function.Spec{
		Params: params,
		Type:   conversion.ReturnTypeForValues,
		Impl: func(args []cty.Value, resultType cty.Type) (cty.Value, error) {
			return convert.Convert(args[0], resultType)
		},
	})
}

// A missing implementation is not a Terraform evaluation error. In particular,
// try and can must not select a fallback merely because the host could not
// bind this attribute. Preserve the uncertainty through the HCL evaluator.
var unknownFunction = function.New(&function.Spec{
	VarParam: &function.Parameter{Name: "args", Type: cty.DynamicPseudoType, AllowNull: true, AllowUnknown: true, AllowDynamicType: true},
	Type:     function.StaticReturnType(cty.DynamicPseudoType),
	Impl:     func([]cty.Value, cty.Type) (cty.Value, error) { return cty.DynamicVal, nil },
})

var recursiveTemplateCall = function.New(&function.Spec{
	VarParam: unknownFunction.VarParam(),
	Type: func([]cty.Value) (cty.Type, error) {
		return cty.NilType, errors.New("cannot call a template function from within a template")
	},
})

func (a *expressionReader) functions(e hcl.Expression) map[string]function.Function {
	if a.funcs == nil {
		a.funcs = maps.Clone(pureFunctions)
		template := a.templateFile()
		a.funcs["templatefile"] = template
		a.funcs["core::templatefile"] = template
	}
	registerUnknownFunctions(a.funcs, e)
	return a.funcs
}

func registerUnknownFunctions(funcs map[string]function.Function, e hcl.Expression) {
	visitFunctionCalls(e, func(call *hclsyntax.FunctionCallExpr) {
		if _, known := funcs[call.Name]; !known {
			funcs[call.Name] = unknownFunction
		}
	})
}

func visitFunctionCalls(e hcl.Expression, visit func(*hclsyntax.FunctionCallExpr)) {
	if node, ok := e.(hclsyntax.Node); ok {
		_ = hclsyntax.VisitAll(node, func(n hclsyntax.Node) hcl.Diagnostics {
			if call, yes := n.(*hclsyntax.FunctionCallExpr); yes {
				visit(call)
			}
			return nil
		})
	} else if pairs, d := hcl.ExprMap(e); !d.HasErrors() {
		for _, pair := range pairs {
			visitFunctionCalls(pair.Key, visit)
			visitFunctionCalls(pair.Value, visit)
		}
	} else if list, d := hcl.ExprList(e); !d.HasErrors() {
		for _, item := range list {
			visitFunctionCalls(item, visit)
		}
	} else if tmpl := jsonTemplate(e); tmpl != nil {
		visitFunctionCalls(tmpl, visit)
	}
}

// templatefile may occur inside an overridden iterator expression that the host
// cannot bind. HCL evaluates the template with only its explicit variables.
func (a *expressionReader) templateFile() function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{{Name: "path", Type: cty.String, AllowMarked: true}, {Name: "vars", Type: cty.DynamicPseudoType, AllowMarked: true}},
		Type:   function.StaticReturnType(cty.DynamicPseudoType),
		Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
			if args[0].IsMarked() || args[1].ContainsMarked() {
				return cty.DynamicVal, nil
			}
			path := args[0].AsString()
			// Home expansion is host-specific. An unresolved path remains unknown.
			if strings.HasPrefix(path, "~") {
				return cty.DynamicVal, nil
			}
			if !filepath.IsAbs(path) {
				if a.root == "" {
					a.root = a.lintRoot()
				}
				if a.root == "" {
					return cty.DynamicVal, nil
				}
				path = filepath.Join(a.root, path)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return cty.NilVal, err
			}
			if !utf8.Valid(data) {
				return cty.NilVal, errors.New("template is not UTF-8")
			}
			tmpl, d := hclsyntax.ParseTemplate(data, path, hcl.InitialPos)
			if d.HasErrors() {
				return cty.NilVal, d
			}
			if ty := args[1].Type(); !ty.IsObjectType() && !ty.IsMapType() {
				return cty.NilVal, errors.New("template vars must be an object or map")
			}
			vars := args[1].AsValueMap()
			// Terraform checks every free variable before evaluating the template,
			// including references inside a try or an unselected branch.
			for _, ref := range tmpl.Variables() {
				if _, exists := vars[ref.RootName()]; !exists {
					return cty.NilVal, errors.New("template references a variable missing from vars")
				}
			}
			for name := range vars {
				if !hclsyntax.ValidIdentifier(name) {
					return cty.NilVal, errors.New("invalid template variable name")
				}
			}
			funcs := maps.Clone(pureFunctions)
			for _, name := range []string{"templatefile", "templatestring", "core::templatefile", "core::templatestring"} {
				funcs[name] = recursiveTemplateCall
			}
			registerUnknownFunctions(funcs, tmpl)
			v, d := tmpl.Value(&hcl.EvalContext{Variables: vars, Functions: funcs})
			if d.HasErrors() {
				return cty.NilVal, d
			}
			if v.IsNull() {
				return cty.NilVal, errors.New("template result is null")
			}
			return v, nil
		},
	})
}

// Ranges are relative to the host's original directory, including in a
// language-server session where the process working directory can be stale.
func (a *expressionReader) lintRoot() string {
	body, err := a.runner.GetModuleContent(&hclext.BodySchema{Blocks: []hclext.BlockSchema{{Type: "resource", LabelNames: []string{"type", "name"}}, {Type: "module", LabelNames: []string{"name"}}}}, &tflint.GetModuleContentOption{ModuleCtx: tflint.RootModuleCtxType, ExpandMode: tflint.ExpandModeNone})
	if err != nil || len(body.Blocks) == 0 {
		return ""
	}
	dir := filepath.Dir(body.Blocks[0].DefRange.Filename)
	if filepath.IsAbs(dir) {
		return dir
	}
	original, err := a.runner.GetOriginalwd()
	if err != nil {
		return ""
	}
	return filepath.Join(original, dir)
}
