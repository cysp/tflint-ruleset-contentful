//go:build integration

package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func testFiniteSetPredicates(t *testing.T) {
	root := fixture(t)
	path := filepath.Join(root, "main.tf")
	base := replaceOnce(t, readFile(t, path), `type        = "RichText"`, `type        = "Symbol"`) + `
variable "second" {
  type=bool
  nullable=false
}
variable "pick" {
  type=bool
  nullable=false
}
locals {
  ids=setunion(toset(["SITE"]),toset(var.pick ? ["HELP"] : []))
  selected=[for id in sort(tolist(local.ids)): id if id=="SITE"]
  word=[for id in sort(tolist(local.ids)): "true" if id=="SITE"]
  maybe_word=[for id in sort(tolist(local.ids)): var.pick ? "invalid" : "true" if id=="SITE"]
  single=length(local.selected)==1
  filenames=[for id in sort(tolist(local.ids)): "main.tf" if id=="SITE"]
  protected=[for id in sort(tolist(local.ids)): sensitive(id) if id=="SITE"]
  fallible=[for id in sort(tolist(local.ids)): tonumber(id=="HELP"?"invalid":"1") if true]
  empty=[for id in sort(tolist(local.ids)): id if id=="GONE"]
  several=[for id in sort(tolist(setunion(local.ids,["MORE"]))): id if id!="HELP"]
  guarded=[for id in sort(tolist(local.ids)): id if try(tobool(var.pick ? "invalid" : "true"),false)]
  optional=[for id in sort(tolist(local.ids)): id if id=="HELP"]
  size=core::length(local.ids)
  enough=local.size >= 1
  converted=setunion(["SITE", 1],toset(var.pick ? ["HELP"] : []))
  marked=setunion(["SITE"], var.pick ? [sensitive("HELP")] : [])
  once=uuid()
  ok_operand=var.pick ? "false" : "true"
  ok_alias=local.ok_operand
  unsafe_operand=var.pick ? "invalid" : "true"
  private_operand=var.pick ? "false" : (can(tonumber(var.secret)) ? "true" : "invalid")
  tentative=try(true || (var.pick ? "invalid" : "true"),false)
  booleans=concat([local.tentative],var.pick?[false]:[])
  tentative_ids=setunion([local.tentative ? "SITE" : "OTHER"],var.pick?["OTHER"]:[])
  latent=length([tonumber(var.key)])
  released=nonsensitive(sensitive("SITE"))
  bad=jsonencode({size={min=8,max=2}})
  good=jsonencode({size={min=1,max=2}})
}
`
	for _, tc := range []struct {
		name, guard string
		warn        bool
	}{
		{"set upper bound with two unresolved operands", `length(local.ids)<=length([var.pick,var.second])`, true},
		{"filtered length", `length(local.selected)==1`, true},
		{"filtered guard alias", `local.single`, true},
		{"filtered convertible Boolean guard", `one(local.word)`, true},
		{"filtered invalid Boolean guard", `one(local.maybe_word)`, false},
		{"filtered index", `local.selected[0]=="SITE"`, true},
		{"filtered single member", `one(local.selected)=="SITE"`, true},
		{"filtered repeated local", `join(",",local.selected)==one(local.selected)`, true},
		{"filtered join", `join(",",local.selected)=="SITE"`, true},
		{"filtered list conversion", `tolist(local.selected)==tolist(["SITE"])`, true},
		{"filtered JSON encoding", `jsonencode(local.selected)==jsonencode(["SITE"])`, true},
		{"filtered list single member", `one(tolist(local.selected))=="SITE"`, true},
		{"filtered set single member", `one(toset(local.selected))=="SITE"`, true},
		{"filtered empty single member", `core::one(local.empty)==null`, true},
		{"filtered caught excess members", `try(one(local.several),"fallback")=="fallback"`, true},
		{"filtered caught error changes the filter", `length(local.guarded)>0`, false},
		{"filtered optional member", `one(local.optional)=="HELP"`, false},
		{"filtered caught index", `try(local.optional[0],"NONE")=="HELP"`, false},
		{"filtered host-only call under try", `try(file(one(local.filenames))=="absent",true)`, false},
		{"filtered protected member", `length(local.protected)==1`, false},
		{"filtered fallible comparison operand", `length(local.selected)==try(length([tonumber(var.key)]),2)`, false},
		{"filtered caught conversion in comparison", `length(local.selected)==try(length([tonumber(var.pick ? "bad" : "1")]),2)`, false},
		{"filtered fallible row", `try(length(local.fallible),0)>0`, false},
		{"any required", `anytrue([for id in local.ids:id=="SITE"])`, true},
		{"all possible", `core::alltrue([for id in local.ids:id!="GONE"])`, true},
		{"required false", `!alltrue([for id in local.ids:id!="SITE"])`, true},
		{"sorted set", `anytrue([for id in sort(tolist(local.ids)):id=="SITE"])`, true},
		{"set key is the member", `alltrue([for k,id in local.ids:k==id])`, true},
		{"ordered position is optional", `anytrue([for i,id in sort(tolist(local.ids)):i==0 && id=="SITE"])`, false},
		{"list conversion has no proven position", `anytrue([for i,id in tolist(local.ids):i==0 && id=="SITE"])`, false},
		{"empty universal", `alltrue([for id in local.ids:false if id=="GONE"])`, true},
		{"empty existential", `!anytrue([for id in local.ids:true if id=="GONE"])`, true},
		{"null is not true", `!alltrue([for id in local.ids:id=="SITE"?null:true])`, true},
		{"all nulls", `!anytrue([for id in local.ids:null])`, true},
		{"converted Boolean strings", `anytrue([for id in local.ids:id=="SITE"?"true":"false"])`, true},
		{"invalid optional Boolean", `anytrue([for id in local.ids:id=="SITE"?"true":"invalid"])`, false},
		{"invalid optional lookup", `alltrue([for id in local.ids:{SITE=false}[id]])`, false},
		{"negative witness cannot hide a bad optional lookup", `!alltrue([for id in local.ids:{SITE=false}[id]])`, false},
		{"optional filtered before lookup", `!alltrue([for id in local.ids:{SITE=false}[id] if id=="SITE"])`, true},
		{"caught row conversion", `anytrue([for id in local.ids : try((id!="GONE") || (var.pick ? "invalid" : "true"),false)])`, false},
		{"all alternatives convert", `anytrue([for id in local.ids : try((id!="GONE") || (var.pick ? "false" : "true"),false)])`, true},
		{"dual alternatives convert", `!alltrue([for id in local.ids : try((id=="GONE") && (var.pick ? "false" : "true"),true)])`, true},
		{"unimplemented row function can fail", `anytrue([for id in local.ids:try(length([file("absent-${id}")])==1,false)])`, false},
		{"shadows var while alias reads module var", `anytrue([for var in local.ids:try((var!="GONE") || local.ok_alias,false)])`, true},
		{"aliased conversion can fail", `anytrue([for var in local.ids:try((var!="GONE") || local.unsafe_operand,false)])`, false},
		{"protected computed local operand", `anytrue([for id in local.ids:try((id!="GONE") || local.private_operand,false)])`, false},
		{"caught dual conversion", `!alltrue([for id in local.ids : try((id=="GONE") && (var.pick ? "invalid" : "true"),true)])`, false},
		{"caught filter conversion", `anytrue([for id in local.ids:true if try((id!="GONE") || (var.pick ? "invalid" : "true"),false)])`, false},
		{"unknown filter can fail", `anytrue([for id in local.ids:true if id=="SITE" || tonumber(var.key)>0])`, false},
		{"known shape can conceal failing input", `alltrue([for id in local.ids:length([tonumber(var.key)])==1])`, false},
		{"derived local can conceal failing input", `alltrue([for id in local.ids:local.latent==1])`, false},
		{"unknown row", `anytrue([for id in local.ids: id==var.key])`, false},
		{"declared protected row", `anytrue([for id in local.ids:id==var.secret])`, false},
		{"marked result", `anytrue([for id in local.ids:sensitive(id=="SITE")])`, false},
		{"possibly marked optional result", `anytrue([for id in local.ids:id=="SITE"?true:sensitive(false)])`, false},
		{"explicitly released match", `anytrue([for id in local.ids:id==local.released])`, true},
		{"volatile row", `anytrue([for id in local.ids:uuid()!=id])`, false},
		{"direct partial sequence", `anytrue(concat([true],var.pick ? [false]:[]))`, true},
		{"fallible required sequence term", `anytrue(local.booleans)`, false},
		{"fallible mapped sequence term", `anytrue([for value in local.booleans:value])`, false},
		{"fallible required set term", `anytrue([for id in local.tentative_ids:id=="SITE"])`, false},
		{"set membership shares the same term proof", `contains(local.tentative_ids,"SITE")`, false},
		{"direct optional witness", `anytrue(concat([false],var.pick ? [true]:[]))`, false},
		{"any optional", `anytrue([for id in local.ids:id=="HELP"])`, false},
		{"all optional", `alltrue([for id in local.ids:id!="HELP"])`, false},
		{"required", `contains(local.ids,"SITE")`, true},
		{"nonempty", `length(local.ids)>0`, true},
		{"excluded", `!core::contains(local.ids,"GONE")`, true},
		{"local length alias", `local.enough`, true},
		{"inclusive upper bound", `2 >= local.size`, true},
		{"strict endpoint false", `!(local.size < 1)`, true},
		{"touching endpoint ambiguous", `local.size >= 2`, false},
		{"inclusive converted numeric threshold", `local.size >= "1"`, true},
		{"upper bound and negation", `!(3 <= local.size)`, true},
		{"disjoint cardinalities", `local.size != 3`, true},
		{"exact cardinality", `length(setsubtract(local.ids,["HELP"])) == 1`, true},
		{"converted list and set", `contains(toset(sort(tolist(local.ids))),"SITE")`, true},
		{"disjoint sets", `length(setintersection(toset(sort(tolist(local.ids))),["GONE"])) == 0`, true},
		{"conjunction", `contains(local.ids,"SITE") && !contains(local.ids,"GONE")`, true},
		{"converted operand", `contains(local.converted,"1")`, true},
		{"different search type", `!contains(local.converted,1)`, true},
		{"null set member contributes to length", `length(setunion(local.ids,[tostring(null)])) >= 2`, true},
		{"null search delegated to the host", `try(contains(setunion(local.ids,[tostring(null)]),tonumber(null)),false)`, false},
		{"nullable member could fail sort", `length(sort(setunion(local.ids,var.pick ? [tostring(null)] : []))) > 0`, false},
		{"possible mark promotion", `contains(local.marked,"SITE")`, false},
		{"explicit public search value", `contains(local.ids,nonsensitive(sensitive("SITE")))`, true},
		{"marked search value", `contains(local.ids,sensitive("SITE"))`, false},
		{"caught protected threshold", `local.size > (can(tonumber(var.secret)) ? 0 : 0)`, false},
		{"volatile subtraction", `contains(setsubtract(setunion([local.once],local.ids),[local.once]),local.once)`, false},
		{"conversion can fail", `try(length(setunion(toset(concat([true],var.pick ? [1] : [])),["SITE"])),0) > 0`, false},
		{"unknown search", `contains(local.ids,var.key)`, false},
		{"one valid arm", `local.size == 1`, false},
		{"optional", `contains(local.ids,"HELP")`, false},
		{"optional cardinality", `length(local.ids)>1`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := replaceOnce(t, base, "validations = local.rules", "validations = ["+tc.guard+" ? local.bad : local.good]")
			writeFile(t, path, src)
			command(t, root, 0, "terraform", "validate")
			if tc.warn {
				lintSpans(t, root, "main.tf", src, map[string]string{"size.max must be at least min": "2"})
				writeFile(t, path, replaceOnce(t, src, "min=8,max=2", "min=1,max=2"))
			}
			lint(t, root)
		})
	}
	t.Run("decisive logical operands", func(t *testing.T) {
		const missing = `file("absent.txt")==""`
		conditions := []string{
			`contains(local.ids,"SITE") || ` + missing,
			`!(contains(local.ids,"GONE") && ` + missing + `)`,
			`local.enough || ` + missing,
			`contains(local.ids,"SITE") || !(` + missing + `)`,
			`contains(local.ids,"SITE") || core::startswith(file("absent.txt"),"X")`,
		}
		for _, guard := range conditions {
			src := replaceOnce(t, base, "validations = local.rules", "validations = [("+guard+") ? local.bad : local.good]")
			writeFile(t, path, src)
			command(t, root, 0, "terraform", "validate")
			lintSpans(t, root, "main.tf", src, map[string]string{"size.max must be at least min": "2"})
			writeFile(t, path, replaceOnce(t, src, "min=8,max=2", "min=1,max=2"))
			lint(t, root)
		}
	})

	t.Run("unresolved conversions and protected operands", func(t *testing.T) {
		// A failed string operand has no proven Boolean type. A successful
		// comparison or predicate can still depend on protected inputs.
		for _, right := range []string{
			`file("absent.txt")`,
			`(sensitive(var.pick)==true)`,
			`can(tonumber(var.secret))`,
		} {
			t.Run(right, func(t *testing.T) {
				src := replaceOnce(t, base, "validations = local.rules", `validations = [(contains(local.ids,"SITE") || `+right+`) ? local.bad : local.good]`)
				writeFile(t, path, src)
				lint(t, root)
			})
		}

		for _, guard := range []string{
			`contains(local.ids,"HELP") || file("absent.txt")==""`,
			`contains(local.ids,"GONE") || file("absent.txt")==""`,
			`contains(local.ids,"SITE") || (var.pick ? "invalid" : "true")`,
			`contains(local.ids,"SITE") || [true]`,
		} {
			src := replaceOnce(t, base, "validations = local.rules", "validations = try([("+guard+") ? local.bad : local.good],[local.good])")
			writeFile(t, path, src)
			lint(t, root)
		}
	})

	t.Run("declared Boolean domain", func(t *testing.T) {
		src := replaceOnce(t, base, "validations = local.rules", `validations = [anytrue([for id in local.ids: true if id=="SITE" || var.guard]) ? local.bad : local.good]`)
		writeFile(t, path, src)
		for _, tc := range []struct{ filename, required, nullable string }{
			{"guard.tf", "variable \"guard\" {\n type=bool\n nullable=false\n}\n", "variable \"guard\" {type=bool}"},
			{"guard.tf.json", `{"variable":{"guard":{"type":"bool","nullable":false}}}`, `{"variable":{"guard":{"type":"bool","nullable":true}}}`},
		} {
			decl := filepath.Join(root, tc.filename)
			writeFile(t, decl, tc.required)
			lintSpans(t, root, "main.tf", src, map[string]string{"size.max must be at least min": "2"})
			writeFile(t, decl, tc.nullable)
			lint(t, root)
			if tc.filename == "guard.tf" {
				writeFile(t, decl, "")
			}
		}
	})
	t.Run("nested quantifier uses both iterator scopes", func(t *testing.T) {
		src := replaceOnce(t, base, "validations = local.rules", `validations = [for lookup in ["SITE"]: anytrue([for local in local.ids:local==lookup]) ? local.bad : local.good]`)
		writeFile(t, path, src)
		lintSpans(t, root, "main.tf", src, map[string]string{"size.max must be at least min": "2"})
		writeFile(t, path, replaceOnce(t, src, "min=8,max=2", "min=1,max=2"))
		lint(t, root)
	})
	t.Run("enclosing binding", func(t *testing.T) {
		strict := replaceOnce(t, base, "validations = local.rules", "validations = [local.good]")
		strict = replaceOnce(t, strict, "  provider        = cms.editor", "  for_each = {article={flag=FLAG}}\n  provider        = cms.editor")
		const target = `[jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })]`
		for _, tc := range []struct {
			name, flag, validation string
			want                   bool
		}{
			{"unstable instance value", "local.tentative", `[anytrue([for id in local.ids:id=="SITE" && each.value.flag]) ? local.bad : local.good]`, false},
			{"unstable instance filter", "local.tentative", `[anytrue([for id in local.ids:true if id=="SITE" && each.value.flag]) ? local.bad : local.good]`, false},
			{"stable instance alias", `try(true || local.ok_alias,false)`, `[anytrue([for id in local.ids:id=="SITE" && each.value.flag]) ? local.bad : local.good]`, true},
			{"protected instance", "sensitive(true)", `[anytrue([for id in local.ids:id=="SITE" && each.value.flag]) ? local.bad : local.good]`, false},
			{"explicit public instance", "nonsensitive(sensitive(true))", `[anytrue([for id in local.ids:id=="SITE" && each.value.flag]) ? local.bad : local.good]`, true},
			{"literal instance", "true", `[anytrue([for id in local.ids:id=="SITE" && each.value.flag]) ? local.bad : local.good]`, true},
			{"static key has independent value", "local.tentative", `[anytrue([for id in local.ids:id=="SITE" && each.key=="article"]) ? local.bad : local.good]`, true},
			{"enclosing tuple row", "true", `[for row in [{flag=local.tentative}]:anytrue([for id in local.ids:id=="SITE" && row.flag]) ? local.bad : local.good]`, false},
			{"outer values row", "true", `[for row in values({first={flag=local.tentative}}):anytrue([for id in local.ids:id=="SITE" && row.flag]) ? local.bad : local.good]`, false},
			{"outer values preserves public sibling", "true", `[for row in values({first={flag=true,label=var.key}}):anytrue([for id in local.ids:id=="SITE" && row.flag]) ? local.bad : local.good]`, true},
			{"first values row varies", "true", `[for i,row in values({z={flag=true},a={flag=local.tentative}}):anytrue([for id in local.ids:id=="SITE" && row.flag]) ? local.bad : local.good if i==0]`, false},
			{"last values row constant", "true", `[for i,row in values({z={flag=true},a={flag=local.tentative}}):anytrue([for id in local.ids:id=="SITE" && row.flag]) ? local.bad : local.good if i==1]`, true},
			{"scoped absent file behind map conversion", "true", `[for outer in ["missing.txt"]: [for row in values(tomap({a={flag=try(length([file(outer)])==1,false)}})): anytrue([for id in local.ids:id=="SITE" && row.flag]) ? local.bad : local.good][0]]`, false},
			{"scoped absent file behind list conversion", "true", `[for outer in ["missing.txt"]: [for row in tolist([{flag=try(length([file(outer)])==1,false)}]): anytrue([for id in local.ids:id=="SITE" && row.flag]) ? local.bad : local.good][0]]`, false},
			{"module present file behind conversion", "true", `[for outer in ["unused"]: [for row in values(tomap({a={flag=try(length([file("main.tf")])==1,false)}})): anytrue([for id in local.ids:id=="SITE" && row.flag]) ? local.bad : local.good][0]]`, true},
			{"module absent file behind conversion", "true", `[for outer in ["unused"]: [for row in values(tomap({a={flag=try(length([file("missing.txt")])==1,false)}})): anytrue([for id in local.ids:id=="SITE" && row.flag]) ? local.bad : local.good][0]]`, false},
			{"scoped working operation behind conversion", "true", `[for outer in ["visible"]: [for row in values(tomap({a={flag=try(length([upper(outer)])==1,false)}})): anytrue([for id in local.ids:id=="SITE" && row.flag]) ? local.bad : local.good][0]]`, true},
			{"stable enclosing tuple row", "true", `[for row in [{flag=try(true || local.ok_alias,false)}]:anytrue([for id in local.ids:id=="SITE" && row.flag]) ? local.bad : local.good]`, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				src := replaceOnce(t, replaceOnce(t, strict, "FLAG", tc.flag), target, tc.validation)
				writeFile(t, path, src)
				if tc.want {
					lintSpans(t, root, "main.tf", src, map[string]string{"size.max must be at least min": "2"})
					writeFile(t, path, replaceOnce(t, src, "min=8,max=2", "min=1,max=2"))
				}
				lint(t, root)
			})
		}
	})
	for _, tc := range []struct{ name, arms string }{
		{"unknown unselected string", "local.bad : var.serialized"},
		{"unknown selected message", "jsonencode({size={min=8,max=2},message=var.serialized}) : local.good"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := replaceOnce(t, base, "validations = local.rules", "validations = [one(local.selected)==\"SITE\" ? "+tc.arms+"]")
			writeFile(t, path, src)
			lintSpans(t, root, "main.tf", src, map[string]string{"size.max must be at least min": "2"})
			writeFile(t, path, strings.ReplaceAll(src, "min=8,max=2", "min=1,max=2"))
			lint(t, root)
		})
	}
	t.Run("filtered guard with converted arm", func(t *testing.T) {
		const validation = `[length(local.selected)==1 ? jsonencode({regexp={pattern=tolist([1,jsondecode(var.pick ? "\"a\"" : "\"b\"")])[0]}}) : local.good]`
		src := replaceOnce(t, base, "validations = local.rules", "validations = "+validation)
		writeFile(t, path, src)
		lint(t, root)
		for _, pick := range []string{"false", "true"} {
			t.Setenv("TF_VAR_pick", pick)
			lint(t, root)
		}
	})
	t.Run("count supplies the index", func(t *testing.T) {
		src := replaceOnce(t, base, "validations = local.rules", "validations = [local.good]")
		src = replaceOnce(t, src, "  provider        = cms.editor", "  count = local.tentative ? 1 : 0\n  provider        = cms.editor")
		src = replaceOnce(t, src, `[jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })]`, `[anytrue([for id in local.ids:id=="SITE" && count.index==0]) ? local.bad : local.good]`)
		writeFile(t, path, src)
		lint(t, root)
		src = replaceOnce(t, src, "count = local.tentative ? 1 : 0", "count = 1")
		writeFile(t, path, src)
		lintSpans(t, root, "main.tf", src, map[string]string{"size.max must be at least min": "2"})
		writeFile(t, path, replaceOnce(t, src, "min=8,max=2", "min=1,max=2"))
		lint(t, root)
	})
	t.Run("retained instance membership", func(t *testing.T) {
		src := replaceOnce(t, base, "validations = local.rules", "validations = [local.good]")
		src = replaceOnce(t, src, "  provider        = cms.editor", "  META\n  provider        = cms.editor")
		src = replaceOnce(t, src, `[jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })]`, `[contains(setunion([VALUE],var.pick?["HELP"]:[]),WANT) ? local.bad : local.good]`)
		for _, tc := range []struct {
			meta, value, want string
			report            bool
		}{
			{`count=local.tentative?1:2`, "tostring(count.index)", `"0"`, true},
			{`for_each=local.tentative?{article={flag="yes",noise=var.key},other={flag="a",noise=""}}:{article={flag="yes",noise=var.key},other={flag="b",noise=""}}`, "each.value.flag", `"yes"`, true},
			{`for_each=local.tentative?{article={flag="yes",noise=var.key},other={flag="a",noise=""}}:{article={flag="no",noise=var.key},other={flag="b",noise=""}}`, "each.value.flag", `"yes"`, false},
			{`for_each=local.tentative?{article={flag="yes",noise=tonumber(var.key)},other={flag="a",noise=0}}:{article={flag="yes",noise=tonumber(var.key)},other={flag="b",noise=0}}`, "each.value.flag", `"yes"`, false},
			{`count=local.tentative?1:0`, "tostring(count.index)", `"0"`, false},
			{`for_each=local.tentative?{article={flag="yes"},other={flag="a"}}:{article={flag="yes"},other={flag="b"}}`, "each.key", `"article"`, true},
			{`for_each=local.tentative?{article={flag="yes"},other={flag="a"}}:{article={flag="yes"},other={flag="b"}}`, "each.value.flag", `"yes"`, true},
			{`for_each=local.tentative?{article={flag="yes"},other={flag="a"}}:{other={flag="b"}}`, "each.key", `"article"`, false},
			{`for_each=local.tentative?{article={flag="yes"},other={flag="a"}}:{article={flag="no"},other={flag="b"}}`, "each.value.flag", `"yes"`, false},
		} {
			input := replaceOnce(t, replaceOnce(t, replaceOnce(t, src, "META", tc.meta), "VALUE", tc.value), "WANT", tc.want)
			writeFile(t, path, input)
			if tc.report {
				lintSpans(t, root, "main.tf", input, map[string]string{"size.max must be at least min": "2"})
				writeFile(t, path, replaceOnce(t, input, "min=8,max=2", "min=1,max=2"))
			}
			lint(t, root)
		}
	})
	t.Run("ephemeral row", func(t *testing.T) {
		src := replaceOnce(t, base, "validations = local.rules", `validations = [anytrue([for id in local.ids:id==nonsensitive(var.temp)]) ? local.bad : local.good]`) + `
variable "temp" {
  type=string
  ephemeral=true
}
`
		writeFile(t, path, src)
		t.Setenv("TF_VAR_temp", "SITE")
		lint(t, root)
	})
	t.Run("predicate in a comprehension filter", func(t *testing.T) {
		src := replaceOnce(t, base, "validations = local.rules", `validations = [for id in ["SITE","HELP"] : local.bad if contains(local.ids,id)]`)
		writeFile(t, path, src)
		lintSpans(t, root, "main.tf", src, map[string]string{"size.max must be at least min": "2"})
		writeFile(t, path, replaceOnce(t, src, "min=8,max=2", "min=1,max=2"))
		lint(t, root)
	})
	t.Run("resource-scoped sets", func(t *testing.T) {
		src := replaceOnce(t, base, "validations = local.rules", "validations = [local.good]")
		src = replaceOnce(t, src, "  provider        = cms.editor", "  for_each = {a=\"OTHER\",b=\"SITE\"}\n  provider        = cms.editor")
		src = replaceOnce(t, src, `[jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })]`,
			`[contains(setunion([each.value],var.pick ? ["HELP"] : []),"SITE") ? local.bad : local.good]`)
		writeFile(t, path, src)
		lintSpans(t, root, "main.tf", src, map[string]string{"size.max must be at least min": "2"})
		writeFile(t, path, replaceOnce(t, src, `b="SITE"`, `b="OTHER"`))
		lint(t, root)
	})
	t.Run("ephemeral search value", func(t *testing.T) {
		src := replaceOnce(t, base, "validations = local.rules", `validations = [contains(local.ids,nonsensitive(var.temporary)) ? local.bad : local.good]`) + `
variable "temporary" {
  type=string
  ephemeral=true
}
`
		writeFile(t, path, src)
		t.Setenv("TF_VAR_temporary", "SITE")
		lint(t, root)
	})
	t.Run("exact length as an ordinary validation operand", func(t *testing.T) {
		src := replaceOnce(t, base, "validations = local.rules", `validations = [jsonencode({size={min=length(setsubtract(local.ids,["HELP"])),max=0}})]`)
		writeFile(t, path, src)
		lintSpans(t, root, "main.tf", src, map[string]string{"size.max must be at least min": "0"})
		writeFile(t, path, replaceOnce(t, src, `["HELP"])),max=0`, `["HELP"])),max=1`))
		lint(t, root)
	})
}
