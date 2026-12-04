//go:build integration

package main

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func testDuplicateMembers(t *testing.T) {
	root := fixture(t)
	main := filepath.Join(root, "main.tf")
	control := readFile(t, main)
	cases := []struct{ bad, good, message string }{
		{`{"enabledNodeTypes":[],"enabledNodeTypes":[],"message":"first","message":"second"}`, `{"enabledNodeTypes":[],"message":"second"}`, `duplicate JSON object member (at "/enabledNodeTypes")`},
		{`{"enabledMarks":false,"\u0065nabledMarks":[]}`, `{"enabledMarks":[]}`, `duplicate JSON object member (at "/enabledMarks")`},
		{`{"nodes":{"entry-hyperlink":[{"size":{"min":1}},{"size":{"min":1,"min":2}}]}}`, `{"nodes":{"entry-hyperlink":[{"size":{"min":1}},{"size":{"min":2}}]}}`, `duplicate JSON object member (at "/nodes/entry-hyperlink/1/size/min")`},
		{`{"~a/b":1,"~a\/b":2}`, `{"enabledMarks":[],"message":"{\"~a/b\":1,\"~a/b\":2}"}`, `duplicate JSON object member (at "/~0a~1b")`},
		{`{"size":{"min":9007199254740993,"max":9007199254740992}}`, `{"size":{"min":9007199254740992,"max":9007199254740993}}`, `size.max must be at least min (at "/size/max")`},
	}
	var bad, good []string
	spans := map[string]string{}
	for _, tc := range cases {
		bad = append(bad, strconv.Quote(tc.bad))
		good = append(good, strconv.Quote(tc.good))
		spans[tc.message] = strconv.Quote(tc.bad)
	}
	source := replaceOnce(t, control, "var.serialized,", strings.Join(bad, ",\n    ")+",")
	writeFile(t, main, source)
	command(t, root, 0, "terraform", "validate")
	lintSpans(t, root, "main.tf", source, spans)
	writeFile(t, main, replaceOnce(t, control, "var.serialized,", strings.Join(good, ",\n    ")+","))
	lint(t, root)
}

func testDistinctJSONNames(t *testing.T) {
	root := fixture(t)
	main := filepath.Join(root, "main.tf")
	control := readFile(t, main)
	const decomposed, composed = "e\u0301", "\u00e9"
	for _, tc := range []struct {
		raw  string
		keys []string
	}{
		{`{"e\u0301":1,"\u00e9":2}`, []string{decomposed, composed}},
		{`{"enabledMarks":[],"\u00e9":2}`, []string{composed}},
		{`{"e\u0301":1,"message":null}`, []string{decomposed}},
		{`{"enabledMarks":[],"message":null}`, nil},
	} {
		span := strconv.Quote(tc.raw)
		source := replaceOnce(t, control, "var.serialized,", span+",")
		writeFile(t, main, source)
		want := map[string]string{}
		for _, key := range tc.keys {
			want[fmt.Sprintf("unknown validation selector %q (at %q)", key, "/"+key)] = span
		}
		lintSpans(t, root, "main.tf", source, want)
	}
}
