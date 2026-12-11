package main

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/hcl/v2"
)

type fieldContext struct {
	typ, link string
	item      bool
}

var contexts = map[string]string{
	"in":                   "Symbol Text Integer Number",
	"size":                 "Symbol Text RichText Object Array",
	"range":                "Integer Number",
	"dateRange":            "Date",
	"regexp":               "Symbol Text",
	"prohibitRegexp":       "Symbol Text",
	"unique":               "Symbol Integer Number",
	"linkContentType":      "Link:Entry",
	"linkMimetypeGroup":    "Link:Asset",
	"assetFileSize":        "Link:Asset",
	"assetImageDimensions": "Link:Asset",
	"enabledMarks":         "RichText",
	"enabledNodeTypes":     "RichText",
	"nodes":                "RichText",
}

const (
	marks            = "bold italic underline code superscript subscript strikethrough"
	mimeGroups       = "attachment plaintext image audio video richtext presentation spreadsheet pdfdocument archive code markup message"
	entryNodes       = "embedded-entry-block embedded-entry-inline entry-hyperlink"
	resourceNodes    = "embedded-resource-block embedded-resource-inline resource-hyperlink"
	restrictionNodes = entryNodes + " " + resourceNodes + " embedded-asset-block asset-hyperlink hyperlink"
	nodeTypes        = restrictionNodes + " document paragraph text heading-1 heading-2 heading-3 heading-4 heading-5 heading-6 ordered-list unordered-list list-item hr blockquote quote table table-row table-cell table-header-cell"
)

func contains(words, s string) bool {
	for word := range strings.FieldsSeq(words) {
		if word == s {
			return true
		}
	}
	return false
}

type issue struct {
	message string
	at      hcl.Range
}

type diagnostic struct {
	message, location string
	at                hcl.Range
	selector, context string
	item              bool
}

type diagnostics []diagnostic

func (d diagnostic) issue() issue {
	message := d.message
	if d.selector != "" {
		context := d.context
		if context == "" {
			context = "any possible field context"
			if d.item {
				context = "any possible Array item context"
			}
		}
		message = d.selector + " does not apply to " + context
	}
	return issue{message + d.location, d.at}
}

func (d *diagnostics) report(at origin, format string, args ...any) {
	d.record(at, diagnostic{message: fmt.Sprintf(format, args...)})
}

func (d *diagnostics) record(at origin, finding diagnostic) {
	if at.path != "" {
		finding.location = fmt.Sprintf(" (at %q)", at.path)
	}
	for site := at.source; site != nil; site = site.source {
		if site.Filename == decodedTemplateFile {
			finding.location += fmt.Sprintf(" (template line %d, column %d", site.Start.Line, site.Start.Column)
		} else {
			filename := site.Filename
			if filepath.Dir(filename) == filepath.Dir(at.Filename) {
				filename = filepath.Base(filename)
			}
			finding.location += fmt.Sprintf(" (source %s:%d:%d", filename, site.Start.Line, site.Start.Column)
		}
		if site.path != "" {
			finding.location += fmt.Sprintf(", value path %q", site.path)
		}
		finding.location += ")"
	}
	if at.inputs == nil {
		finding.at = at.Range
		*d = append(*d, finding)
		return
	}
	for _, input := range at.inputs {
		finding.at = input
		*d = append(*d, finding)
	}
}

func (a *diagnostics) checkFields(fields value, spaceID func() string) {
	if a.wholeChoice(fields, func(d *diagnostics, v value) { d.checkFields(v, spaceID) }) {
		return
	}
	for i := range fields.elements {
		a.checkField(fields.placedElement(i), spaceID)
	}
}

func (a *diagnostics) checkField(field value, spaceID func() string) {
	if a.fieldChoice(field, func(d *diagnostics, v value) { d.checkField(v, spaceID) }) {
		return
	}
	context := fieldContext{typ: field.get("type").str, link: field.get("link_type").str}
	rules := field.get("validations")
	a.validationList(rules, context, "")

	if context.typ == "" || context.typ == "RichText" {
		a.checkResourceNodes(field.placedMember("validations"), spaceID)
	}
	if context.typ == "" || context.typ == "Array" {
		a.checkItems(field.get("items"))
	}
}

func (a *diagnostics) checkItems(items value) {
	if a.fieldChoice(items, (*diagnostics).checkItems) {
		return
	}
	context := fieldContext{typ: items.get("type").str, link: items.get("link_type").str, item: true}
	a.validationList(items.get("validations"), context, "")
}

// Unknown rules can supply a missing node. They cannot make a known local
// source eligible for a node that is already explicitly enabled.
func (a *diagnostics) checkResourceNodes(rules value, spaceID func() string) {
	a.checkChoices(rules, func(d *diagnostics, v value) { d.resourceNodes(v, spaceID) })
}

func (a *diagnostics) resourceNodes(rules value, spaceID func() string) {
	configured := map[string][]value{}
	complete := rules.firstGap == nil
	var enabled []value
	seen := map[string]bool{}
	for i, rule := range rules.elements {
		nodes := rules.placedElement(i).placedMember("nodes")
		_, present := rule.members["nodes"]
		if rule.kind == "" || !present && rule.unknownKeys || present && (nodes.kind == "" || nodes.unknownKeys) {
			complete = false
		}
		for name := range nodes.members {
			configured[name] = append(configured[name], nodes.placedMember(name))
		}
		names := rule.placedMember("enabledNodeTypes")
		for j := range names.elements {
			v := names.placedElement(j)
			if contains(resourceNodes, v.str) && !seen[v.str] {
				enabled = append(enabled, v)
				seen[v.str] = true
			}
		}
	}
	for _, v := range enabled {
		configs := configured[v.str]
		if len(configs) == 0 && complete {
			a.report(v.placement(v.at), "enabled %s requires nodes.%s.allowedResources", v.str, v.str)
		}
		for _, config := range configs {
			a.checkSourceSpace(config.placedMember("allowedResources"), v.str, spaceID)
		}
	}
}

func (a *diagnostics) checkSourceSpace(resources value, node string, spaceID func() string) {
	for i := range resources.elements {
		desc := resources.placedElement(i)
		typ, hasType := desc.members["type"]
		if !hasType || typ.kind != "" && typ.str != "Contentful:Entry" {
			continue
		}
		source := desc.placedMember("source")
		if parts := sourceCRN.FindStringSubmatch(source.str); parts != nil && parts[1] == spaceID() {
			a.report(source.placement(source.at), "resource source for enabled %s must refer to a different space than the content type", node)
		}
	}
}

// An unknown may satisfy any required type. Only diagnose a concrete mismatch.
func (a *diagnostics) expect(v value, kinds, label string) bool {
	if v.kind == "" {
		return false
	}
	if contains(kinds, v.kind) {
		return true
	}
	a.report(v.at, "%s must be %s (got %s)", label, strings.ReplaceAll(kinds, " ", " or "), v.kind)
	return false
}

func (a *diagnostics) members(v value, label, allowed, required string) bool {
	var missing []string
	for k := range strings.FieldsSeq(required) {
		if _, ok := v.members[k]; !ok {
			missing = append(missing, strconv.Quote(k))
		}
	}
	return a.checkMembers(v, label, allowed, missing)
}

func (a *diagnostics) checkMembers(v value, label, allowed string, missing []string) bool {
	if !a.expect(v, "object", label) {
		return false
	}
	if v.unknownKeys {
		missing = nil
	}
	var unexpected []string
	for _, k := range v.keys() {
		if !contains(allowed, k) {
			unexpected = append(unexpected, k)
		}
	}
	if len(unexpected) == 1 && len(missing) == 1 {
		k := unexpected[0]
		a.report(v.get(k).keyAt, "unknown %s member %q (requires %s)", label, k, missing[0])
		return true
	}
	for _, k := range unexpected {
		a.report(v.get(k).keyAt, "unknown %s member %q", label, k)
	}
	for _, requirement := range missing {
		a.report(v.at, "%s requires %s", label, requirement)
	}
	return true
}

func (c fieldContext) allows(selector string) bool {
	allowed := contexts[selector]
	if target, ok := strings.CutPrefix(allowed, "Link:"); ok {
		return (c.typ == "" || c.typ == "Link") && (c.link == "" || c.link == target)
	}
	if c.item {
		// Symbol is the only non-Link item type with validation selectors.
		return (c.typ == "" || c.typ == "Symbol") && contains(allowed, "Symbol")
	}
	return c.typ == "" || contains(allowed, c.typ)
}

func (c fieldContext) String() string {
	switch {
	case c.typ == "" && c.link != "":
		return "link_type " + c.link
	case c.typ == "Link" && c.link != "":
		return "Link to " + c.link
	case c.item && c.typ == "":
		return "Array items"
	case c.item:
		return c.typ + " Array items"
	default:
		return c.typ
	}
}

func (a *diagnostics) validation(v value, c fieldContext, node string) {
	a.checkChoices(v, func(d *diagnostics, v value) { d.checkValidation(v, c, node) })
}

func (a *diagnostics) checkValidation(v value, c fieldContext, node string) {
	switch v.kind {
	case "malformed JSON":
		a.report(v.at, "validation must contain valid JSON")
		return
	case "duplicate JSON member":
		a.report(v.at, "duplicate JSON object member")
		return
	}
	if !a.expect(v, "object", "validation") {
		return
	}
	count := 0
	badKey := false
	for _, k := range v.keys() {
		arg := v.get(k)
		if k == "message" {
			a.expect(arg, "string null", "message")
			continue
		}
		if k == "relationshipType" {
			count++
			a.report(arg.keyAt, "relationshipType requires the Compose assembly-types header")
			continue
		}
		if _, ok := contexts[k]; !ok {
			a.report(arg.keyAt, "unknown validation selector %q", k)
			badKey = true
			continue
		}
		count++
		if node != "" {
			applies := k == "size" || k == "linkContentType" && contains(entryNodes+" "+resourceNodes, node)
			if !applies {
				a.report(v.placement(arg.keyAt), "%s does not apply to the %s node", k, node)
				continue
			}
		} else if !c.allows(k) {
			a.record(v.placement(arg.keyAt), diagnostic{selector: k, context: c.String(), item: c.item})
			continue
		}
		a.argument(k, arg)
	}
	if count > 1 || (count == 0 && !badKey && !v.unknownKeys) {
		a.report(v.at, "validation requires exactly one selector")
	}
}

func (a *diagnostics) validationList(rules value, c fieldContext, node string) {
	if a.wholeChoice(rules, func(d *diagnostics, v value) { d.validationList(v, c, node) }) {
		return
	}
	for i := range rules.elements {
		a.validation(rules.placedElement(i), c, node)
	}
}

func (a *diagnostics) argument(k string, v value) {
	switch k {
	case "unique":
		a.expect(v, "boolean", k)
	case "in":
		if a.list(v, k, true) {
			for _, el := range v.elements {
				a.expect(el, "string number null", "in choice")
			}
		}
	case "linkContentType", "linkMimetypeGroup":
		vocabulary := ""
		if k == "linkMimetypeGroup" {
			vocabulary = mimeGroups
		}
		if v.kind == "string" {
			a.term(v, k, vocabulary)
		} else {
			a.terms(v, k, vocabulary, true)
		}
	case "enabledMarks":
		a.terms(v, k, marks, false)
	case "enabledNodeTypes":
		a.terms(v, k, nodeTypes, false)
	case "regexp", "prohibitRegexp":
		if !a.members(v, k, "pattern flags", "pattern") {
			return
		}
		pattern := v.get("pattern")
		if a.expect(pattern, "string", k+".pattern") && pattern.str == "" {
			a.report(pattern.at, "%s.pattern must be nonempty", k)
		}
		flags := v.get("flags")
		if a.expect(flags, "string null", k+".flags") {
			for _, flag := range flags.str {
				if !strings.ContainsRune("imsug", flag) {
					a.report(flags.at, "unsupported %s flag %q (supported: i, m, s, u, g)", k, flag)
					break
				}
			}
		}
	case "size", "range", "assetFileSize", "dateRange":
		a.bounds(v, k, true)
	case "assetImageDimensions":
		before := len(*a)
		if !a.members(v, k, "width height", "") {
			return
		}
		usable := v.unknownKeys
		for _, axis := range []string{"width", "height"} {
			if dim, ok := v.members[axis]; ok {
				if a.bounds(dim, k+"."+axis, false) {
					usable = true
				}
			}
		}
		if !usable && len(*a) == before {
			a.report(v.at, "%s requires a width or height bound", k)
		}
	case "nodes":
		a.nodes(v)
	}
}

func (a *diagnostics) list(v value, k string, nonempty bool) bool {
	if !a.expect(v, "array", k) {
		return false
	}
	if nonempty && len(v.elements) == 0 && v.firstGap == nil {
		a.report(v.at, "%s must be nonempty", k)
		return false
	}
	return true
}

func (a *diagnostics) terms(v value, k, vocab string, nonempty bool) {
	if a.list(v, k, nonempty) {
		for _, el := range v.elements {
			a.term(el, k, vocab)
		}
	}
}

func (a *diagnostics) term(v value, k, vocab string) {
	if !a.expect(v, "string", k+" value") || vocab == "" || contains(vocab, v.str) {
		return
	}
	// A single adjacent transposition gives an unambiguous spelling hint.
	for word := range strings.FieldsSeq(vocab) {
		if len(v.str) != len(word) {
			continue
		}
		i := 0
		for i < len(word) && v.str[i] == word[i] {
			i++
		}
		if i+1 < len(word) && v.str[i] == word[i+1] && v.str[i+1] == word[i] && v.str[i+2:] == word[i+2:] {
			a.report(v.at, "unknown %s value %q; did you mean %q?", k, v.str, word)
			return
		}
	}
	a.report(v.at, "unknown %s value %q", k, v.str)
}

func (a *diagnostics) nodes(v value) {
	if !a.expect(v, "object", "nodes") {
		return
	}
	for _, node := range v.keys() {
		child := v.get(node)
		if !contains(restrictionNodes, node) {
			a.report(child.keyAt, "unsupported nodes member %q", node)
			continue
		}
		if contains(resourceNodes, node) {
			const members = "validations allowedResources"
			if !a.members(child, node, members, members) {
				continue
			}
			a.resources(child.get("allowedResources"))
			child = child.placedMember("validations")
		}
		if a.list(child, node+" validations", false) {
			a.validationList(child, fieldContext{}, node)
		}
	}
}

// A Contentful:Entry source identifies a space or environment. Entry CRNs
// identify individual references and cannot supply this descriptor.
const resourceID = `[a-zA-Z0-9._-]{1,64}`

var sourceCRN = regexp.MustCompile(`^crn:contentful:::content:spaces/(` + resourceID + `)(/environments/` + resourceID + `)?$`)

func (a *diagnostics) resources(v value) {
	if !a.list(v, "allowedResources", true) {
		return
	}
	sources := map[string]*sourceGroup{}
	fixedPositions := v.hasFixedPositions()
	for _, desc := range v.elements {
		typ := desc.get("type")
		allowed := "type source contentTypes"
		required := "type"
		if typ.str == "Contentful:Entry" {
			required = allowed
		} else if typ.kind == "string" {
			allowed = "type"
		}
		if !a.members(desc, "allowedResources descriptor", allowed, required) {
			continue
		}
		a.expect(typ, "string", "resource type")
		if allowed == "type" {
			continue
		}
		a.terms(desc.get("contentTypes"), "contentTypes", "", true)
		source := desc.placedMember("source")
		if a.expect(source, "string", "resource source") {
			// Contentful resolves a space-only CRN to its master environment.
			key := strings.TrimSuffix(source.str, "/environments/master")
			if !sourceCRN.MatchString(source.str) {
				a.report(source.at, "resource source must be a Contentful space or environment CRN")
				continue
			}
			group := sources[key]
			if group == nil {
				group = &sourceGroup{}
				sources[key] = group
			}
			if group.add(desc, fixedPositions) {
				a.report(source.placement(source.at), "duplicate resource source in allowedResources")
			}
		}
	}
}

// Partially known set members can coalesce. The fully known members survive,
// as does any group of pairwise-distinct descriptors.
type sourceGroup struct {
	known     int
	pending   []value
	witnesses []value
}

func (g *sourceGroup) add(desc value, fixedPositions bool) bool {
	before := max(1, g.known, len(g.witnesses))
	if !desc.partialSetMember {
		g.known++
	}
	if fixedPositions {
		return g.known > 1
	}
	if len(g.witnesses) == 0 {
		if i := slices.IndexFunc(g.pending, desc.distinctDescriptor); i >= 0 {
			g.witnesses = []value{g.pending[i], desc}
			g.pending = nil
		} else {
			g.pending = append(g.pending, desc)
		}
	} else if !slices.ContainsFunc(g.witnesses, func(v value) bool { return !desc.distinctDescriptor(v) }) {
		g.witnesses = append(g.witnesses, desc)
	}
	return max(g.known, len(g.witnesses)) > before
}

func (d value) distinctDescriptor(other value) bool {
	if d.get("source").str != other.get("source").str {
		return true
	}
	left, right := d.get("contentTypes"), other.get("contentTypes")
	if !left.hasFixedPositions() || !right.hasFixedPositions() {
		return false
	}
	if len(left.elements) != len(right.elements) {
		return true
	}
	for i, a := range left.elements {
		b := right.elements[i]
		if a.kind == "string" && b.kind == "string" && a.str != b.str {
			return true
		}
	}
	return false
}
