//go:build integration

package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func testStringSetOperations(t *testing.T) {
	root := fixture(t)
	path := filepath.Join(root, "main.tf")
	base := readFile(t, path) + `
variable "pick" { type=bool }
variable "another" { type=bool }
locals {
  typo="itlaic"
  other="itlaic"
  optional=var.pick ? ["underline"] : []
  left=toset(concat([local.typo,"bold"],local.optional))
  minus=setsubtract(local.left,toset(["bold"]))
  either=setunion(toset([local.typo]),toset(local.optional))
  both=setintersection(local.left,toset([local.typo,"underline"]))
}
`
	const target = "validations = local.rules"
	const message = `unknown enabledMarks value "itlaic"`
	for _, tc := range []struct {
		name, expr string
		bad        bool
	}{
		{"conditional set operands", `sort(setunion([local.typo],var.pick ? toset(["underline"]) : toset([])))`, true},
		{"sorted union", "sort(tolist(local.either))", true},
		{"union duplicate", "sort(setunion(local.either,toset([local.typo])))", true},
		{"union optional only", `sort(setunion(toset(["bold"]),toset(var.pick ? [local.typo] : [])))`, false},
		{"union nested difference", `tolist(setsubtract(local.either,toset(["underline"])))`, true},
		{"intersection three independent operands", `sort(setintersection(local.either,local.left,toset(concat([local.typo],var.another ? ["bold"] : []))))`, true},
		{"sorted suffix", `[element(sort(setunion(toset([local.typo]),toset(var.pick ? ["bold"] : []))),-1)]`, true},
		{"sorted ambiguous index", `[sort(setunion(toset([local.typo]),toset(var.pick ? ["bold"] : [])))[0]]`, false},
		{"unordered singleton", `[tolist(setsubtract(local.either,toset(["underline"])))[0]]`, true},
		{"membership after number conversion", `sort(setsubtract(toset(concat([local.typo,"1"],local.optional)),toset([1])))`, true},
		{"possible null fails sort", `sort(setunion(toset([local.typo]),toset(var.pick ? [tostring(null)] : [])))`, false},
		{"subtraction removes null before sorting", `sort(setsubtract(toset(concat([local.typo],var.pick ? [tostring(null)] : [])),toset([tostring(null)])))`, true},
		{"homogeneous optional numeric operand", `sort(setintersection(setsubtract(toset(concat([local.typo,"1"],local.optional)),toset(var.another ? [1] : [])),[local.typo,"bold"]))`, true},
		{"typed nulls can fail operand conversion", `try(sort(setunion(toset(concat([tonumber(null)],var.pick ? [tobool(null)] : [])),[local.typo])),["bold"])`, false},
		{"incompatible operand can fail", `try(sort(setunion(toset(concat([true],var.pick ? [1] : [])),toset([local.typo]))),["bold"])`, false},
		{"possible promoted mark", `sort(setunion(toset([local.typo]),toset(var.pick ? [sensitive("bold")] : [])))`, false},
		{"caught protected decision", `sort(setunion(toset([local.typo]),toset(can(tobool(var.secret)) ? local.optional : [])))`, false},
		{"explicit public release", `sort(setunion(toset([nonsensitive(sensitive(local.typo))]),toset(local.optional)))`, true},
		{"sorted difference", "sort(tolist(local.minus))", true},
		{"sorted intersection", "sort(tolist(local.both))", true},
		{"set membership", "local.minus", true},
		{"list membership", "tolist(local.both)", true},
		{"list preserves explicit sort", `[tolist(sort(local.minus))[0]]`, true},
		{"set drops explicit sort", `[tolist(toset(sort(local.minus)))[0]]`, false},
		{"sorted fixed prefix", "[sort(tolist(local.minus))[0]]", true},
		{"unsorted ambiguous index", "[tolist(local.minus)[0]]", false},
		{"possible subtraction", `sort(tolist(setsubtract(toset([local.typo,"underline"]),toset(var.pick ? [] : [local.typo]))))`, false},
		{"non-prefix branch agreement", `tolist(setsubtract(toset(var.pick ? ["bold",local.typo] : [local.typo]),toset(["bold"])))`, true},
		{"optional intersection", `sort(tolist(setintersection(local.left,toset(var.another ? [local.typo] : []))))`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := replaceOnce(t, base, target, "validations = [jsonencode({enabledMarks="+tc.expr+"})]")
			writeFile(t, path, src)
			command(t, root, 0, "terraform", "validate")
			if tc.bad {
				lint(t, root, message)
				writeFile(t, path, replaceOnce(t, src, `typo="itlaic"`, `typo="italic"`))
			}
			lint(t, root)
		})
	}
	t.Run("selected member of mixed inputs", func(t *testing.T) {
		for _, tc := range []struct{ name, root, expr string }{
			{"module local alias", `locals { mixed={public=local.typo,unused=uuid()} }
locals { alias=local.mixed }`, `sort(setunion([local.alias.public],local.optional))`},
			{"resource iterator", `locals { rows={article={public=local.typo,unused=bcrypt("public",4)}} }`, `sort(setunion([each.value.public],local.optional))`},
			{"comprehension shadows local", `locals { rows=[{public=local.typo,unused=uuid()}] }`, `sort(setunion([local.public],var.pick ? ["bold"] : []))`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				// Inline the field so resource and comprehension references have their declared scope.
				rule := `jsonencode({enabledMarks=` + tc.expr + `})`
				if tc.name == "comprehension shadows local" {
					rule = "for local in local.rows : " + rule
				}
				field := `merge(local.rich_field,{validations=[` + rule + `]})`
				src := replaceOnce(t, base, "    local.rich_field,", "    "+field+",") + "\n" + tc.root + "\n"
				if tc.name == "resource iterator" {
					src = replaceOnce(t, src, "  provider        = cms.editor", "  for_each = local.rows\n  provider        = cms.editor")
				}
				writeFile(t, path, src)
				command(t, root, 0, "terraform", "validate")
				lint(t, root, message)
				writeFile(t, path, replaceOnce(t, src, `typo="itlaic"`, `typo="italic"`))
				lint(t, root)
			})
		}
	})
	t.Run("selected volatile member", func(t *testing.T) {
		const expr = `sort(setsubtract(toset(concat([local.selected.changing],local.optional)),[local.selected.changing]))`
		src := replaceOnce(t, base, target, `validations = [jsonencode({enabledMarks=`+expr+`})]`) + `
locals {
  mixed={stable=local.typo,changing=uuid()}
  selected=local.mixed
}
`
		writeFile(t, path, src)
		lint(t, root)
		writeFile(t, path, replaceOnce(t, src, expr, `sort(setunion([local.selected[var.pick ? "stable" : "changing"]],local.optional))`))
		lint(t, root)
	})
	t.Run("constructor key protects its selected member", func(t *testing.T) {
		const rhs = `[jsonencode({enabledMarks=sort(setunion([local.obj.chosen],local.optional))})]`
		src := replaceOnce(t, base, target, "validations = "+rhs) + `
locals {obj={(true ? "chosen" : "else")=local.typo,unused=uuid()}}
`
		writeFile(t, path, src)
		lint(t, root, message)
		writeFile(t, path, replaceOnce(t, src, `"chosen" : "else"`, `"chosen" : sensitive("else")`))
		lint(t, root)
	})
	t.Run("repeated readings of volatile terms", func(t *testing.T) {
		const expr = `sort(setsubtract(toset(concat([local.once],local.optional)),[local.once]))`
		for _, call := range []string{`uuid()`, `bcrypt("public",4)`, `timestamp()`, `uuidv5("dns","fixed")`} {
			t.Run(call, func(t *testing.T) {
				src := replaceOnce(t, base, target, `validations = [jsonencode({enabledMarks=`+expr+`})]`) + "\nlocals {\n raw=" + call + "\n once=tostring(local.raw)\n}\n"
				writeFile(t, path, src)
				lint(t, root)
			})
		}
	})
	t.Run("deterministic uuid survives", func(t *testing.T) {
		const expr = `sort(setunion([uuidv5("dns","fixed")],local.optional))`
		src := replaceOnce(t, base, target, `validations = [jsonencode({enabledMarks=`+expr+`})]`)
		writeFile(t, path, src)
		lint(t, root, `unknown enabledMarks value "837c4cc0-018e-5185-ab7b-0d9ad89bfd38"`)
		writeFile(t, path, replaceOnce(t, src, `uuidv5("dns","fixed")`, `"bold"`))
		lint(t, root)
	})
	t.Run("unrelated sibling of volatile operand", func(t *testing.T) {
		src := replaceOnce(t, base, target, `validations = concat(tolist(setsubtract(toset(concat(var.pick ? [local.changing] : [],[local.changing])),[local.changing])),[jsonencode({size={min=9,max=2}})])`) + `
locals {changing=jsonencode({enabledMarks=[uuid()]})}
`
		writeFile(t, path, src)
		lintSpans(t, root, "main.tf", src, map[string]string{"size.max must be at least min": "2"})
		writeFile(t, path, replaceOnce(t, src, "min=9,max=2", "min=1,max=2"))
		lint(t, root)
	})
	t.Run("independent concat sibling", func(t *testing.T) {
		writeFile(t, filepath.Join(root, "maybe.tftpl"), `${pick ? sensitive(good) : good}`)
		for _, tc := range []struct {
			name, arg string
			public    bool
		}{
			{"selected public member", "local.bag.optional", true},
			{"unresolved prefix", `startswith(var.key,"v") ? [local.good] : []`, true},
			{"unresolved suffix", `endswith(var.key,"v") ? [local.good] : []`, true},
			{"unresolved substring", `core::strcontains(var.key,"v") ? [local.good] : []`, true},
			{"public numeric predicate", `pow(length(var.key),2)>1 ? [local.good] : []`, true},
			{"protected host predicate", `endswith(var.secret,"v") ? [local.good] : []`, false},
			{"protected caught conversion", `strcontains(tostring(can(tonumber(var.secret))),"t") ? [local.good] : []`, false},
			{"predicate with possible protected member", `endswith(var.key,"v") ? [sensitive(local.good)] : []`, false},
			{"template introduces mark", `[templatefile("maybe.tftpl",{pick=var.pick,good=local.good})]`, false},
			{"closed host predicate", `var.pick ? [endswith("abc","a") ? local.good : local.good] : []`, true},
			{"possible marked member", `var.pick ? [sensitive(local.good)] : []`, false},
			{"selected protected member", "local.bag.private", false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				src := replaceOnce(t, base, target, `validations = concat(tolist(setunion([local.good],`+tc.arg+`)),[local.bad])`) + `
locals {
  good=jsonencode({size={min=1,max=2}})
  bad=jsonencode({size={min=8,max=2}})
  bag={optional=var.pick ? [local.good] : [],private=var.pick ? [sensitive(local.good)] : []}
}
`
				writeFile(t, path, src)
				if tc.public {
					lint(t, root, "size.max must be at least min")
				} else {
					lint(t, root)
				}
				writeFile(t, path, replaceOnce(t, src, "min=8,max=2", "min=1,max=2"))
				lint(t, root)
			})
		}
	})
	t.Run("selected set arm retains intrinsic sites", func(t *testing.T) {
		src := replaceOnce(t, base, target, `validations = tolist(setunion(local.fixed,var.pick ? [jsonencode({size={min=1,max=2}})] : []))`) + `
locals {
  bad1=jsonencode({size={min=8,max=2}})
  bad2=jsonencode({size={min=9,max=3}})
  fixed=true ? toset([local.bad1,local.bad2]) : toset([])
}
`
		for _, tc := range []struct{ fix1, fix2 bool }{{}, {true, false}, {false, true}, {true, true}} {
			fixed := src
			if tc.fix1 {
				fixed = replaceOnce(t, fixed, "min=8,max=2", "min=1,max=2")
			}
			if tc.fix2 {
				fixed = replaceOnce(t, fixed, "min=9,max=3", "min=1,max=3")
			}
			writeFile(t, path, fixed)
			var want []string
			if !tc.fix1 {
				want = append(want, "2")
			}
			if !tc.fix2 {
				want = append(want, "3")
			}
			for i, issue := range domainIssues(t, root, len(want)) {
				if issue.Message != "size.max must be at least min" {
					t.Errorf("unexpected finding %q", issue.Message)
				}
				checkSpan(t, issue.Range, "main.tf", fixed, want[i])
			}
		}
	})
	t.Run("known input set locates opaque members", func(t *testing.T) {
		src := replaceOnce(t, base, target, `validations = tolist(setunion(var.fixed,var.pick ? [jsonencode({size={min=1,max=2}})] : []))`) + `
variable "fixed" {
  type=set(string)
  default=["{\"size\":{\"min\":88,\"max\":2}}","{\"size\":{\"min\":99,\"max\":3}}"]
}
`
		for _, fix := range []string{"", "88", "99", "both"} {
			fixed := src
			if fix == "88" || fix == "both" {
				fixed = replaceOnce(t, fixed, "88", "1")
			}
			if fix == "99" || fix == "both" {
				fixed = replaceOnce(t, fixed, "99", "1")
			}
			want := map[string]int{"": 2, "88": 1, "99": 1, "both": 0}[fix]
			writeFile(t, path, fixed)
			for _, i := range domainIssues(t, root, want) {
				if !strings.Contains(i.Message, `size.max must be at least min (at "/size/max") (source `) || !strings.Contains(i.Message, `value path "/`) {
					t.Errorf("expected the known input set to locate its own serialized member: %s", i.Message)
				}
				checkSpan(t, i.Range, "main.tf", fixed, "var.fixed")
			}
		}
	})
	t.Run("release preserves ephemerality", func(t *testing.T) {
		const expr = `[jsonencode({enabledMarks=tolist(setunion(toset([local.typo]),toset(concat(local.optional,[nonsensitive(var.temporary)]))))}),jsonencode({enabledMarks=["invalidSibling"]})]`
		src := replaceOnce(t, base, target, "validations = "+expr) + `
variable "temporary" {
  type=string
  ephemeral=true
}
`
		writeFile(t, path, src)
		t.Setenv("TF_VAR_temporary", "redacted-control")
		lint(t, root, `unknown enabledMarks value "invalidSibling"`)
		writeFile(t, path, replaceOnce(t, src, `"invalidSibling"`, `"bold"`))
		lint(t, root)
	})
	t.Run("duplicate repair sites", func(t *testing.T) {
		for _, tc := range []struct {
			name, op                      string
			firstRepaired, secondRepaired bool
			shared                        bool
		}{
			{"required union", `setunion([local.typo],toset(concat([local.other],local.optional)))`, true, true, false},
			{"optional union", `setunion([local.typo],toset(var.pick ? [local.other] : []))`, false, true, false},
			{"shared union", `setunion([local.typo],toset(var.pick ? [local.typo] : []))`, false, true, true},
			{"intersection", `setintersection([local.typo],toset(concat([local.other],local.optional)))`, false, false, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				src := replaceOnce(t, base, target, "validations = [jsonencode({enabledMarks=tolist("+tc.op+")})]")
				writeFile(t, path, src)
				issue := lint(t, root, message)[0]
				span := tc.op
				if tc.shared || tc.name == "intersection" {
					span = `"itlaic"`
				}
				checkSpan(t, issue.Range, "main.tf", src, span)
				for _, tc := range []struct {
					fix string
					bad bool
				}{
					{`typo="itlaic"`, tc.firstRepaired}, {`other="itlaic"`, tc.secondRepaired},
				} {
					fixed := replaceOnce(t, src, tc.fix, strings.Replace(tc.fix, "itlaic", "italic", 1))
					writeFile(t, path, fixed)
					if tc.bad {
						issue := lint(t, root, message)[0]
						checkSpan(t, issue.Range, "main.tf", fixed, `"itlaic"`)
					} else {
						lint(t, root)
					}
				}
				writeFile(t, path, strings.ReplaceAll(src, "itlaic", "italic"))
				lint(t, root)
			})
		}
	})
	t.Run("unordered contextual placements", func(t *testing.T) {
		const use = "local.chosen"
		src := replaceOnce(t, base, target, "validations = "+use)
		src = replaceOnce(t, src, `[jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })]`, use)
		src = replaceOnce(t, src, `type        = "RichText"`, `type        = "Symbol"`) + `
locals {
  first_rule=jsonencode({range={min=1}})
  second_rule=jsonencode({range={min=2}})
  chosen=tolist(setunion([local.first_rule,local.second_rule],toset(var.pick ? [jsonencode({size={min=3}})] : [])))
}
`
		for _, tc := range []struct {
			fix1, fix2 bool
			count      int
		}{{false, false, 4}, {true, false, 2}, {false, true, 2}, {true, true, 0}} {
			fixed := src
			if tc.fix1 {
				fixed = replaceOnce(t, fixed, `name        = "Title"
      type        = "Symbol"`, `name        = "Title"
      type        = "Number"`)
			}
			if tc.fix2 {
				fixed = replaceOnce(t, fixed, `name        = "Body"
    type        = "Symbol"`, `name        = "Body"
    type        = "Number"`)
			}
			writeFile(t, path, fixed)
			bodyLine := strings.Count(fixed[:strings.Index(fixed, use)], "\n") + 1
			titleLine := strings.Count(fixed[:strings.LastIndex(fixed, use)], "\n") + 1
			issues := domainIssues(t, root, tc.count)
			counts := map[int]int{}
			for _, issue := range issues {
				if !strings.HasPrefix(issue.Message, "range does not apply to Symbol (source ") {
					t.Errorf("expected authored selector identity, got %q", issue.Message)
				}
				checkSpan(t, issue.Range, "main.tf", fixed, use)
				counts[issue.Range.Start.Line]++
			}
			if !tc.fix1 && counts[titleLine] != 2 || !tc.fix2 && counts[bodyLine] != 2 {
				t.Errorf("expected two selectors at every remaining Symbol field: %v", counts)
			}
		}
	})
}
