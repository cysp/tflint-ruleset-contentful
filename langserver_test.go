//go:build integration

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// One editor session switches between provider bindings. The final root has no lock file.
func testLanguageServerRoots(t *testing.T) {
	docs := []struct {
		root, mark string
	}{
		{fixture(t), "firstMark"},
		{fixture(t), "otherProviderMark"},
		{fixture(t), "lastMark"},
	}
	versions := filepath.Join(docs[1].root, "versions.tf")
	writeFile(t, versions, replaceOnce(t, readFile(t, versions), "cysp/contentful", "example/other"))
	if err := os.Remove(filepath.Join(docs[2].root, ".terraform.lock.hcl")); err != nil {
		t.Fatal(err)
	}
	var input bytes.Buffer
	send := func(method string, params any, id int) {
		message := map[string]any{"jsonrpc": "2.0", "method": method, "params": params}
		if id != 0 {
			message["id"] = id
		}
		body, err := json.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&input, "Content-Length: %d\r\n\r\n%s", len(body), body)
	}

	send("initialize", map[string]any{"capabilities": map[string]any{}}, 1)
	send("initialized", map[string]any{}, 0)
	want := map[string]string{}
	for index, doc := range docs {
		path, err := filepath.EvalSymlinks(filepath.Join(doc.root, "main.tf"))
		if err != nil {
			t.Fatal(err)
		}
		uri := &url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(path), "/")}
		if index != 1 {
			want[uri.String()] = fmt.Sprintf("unknown enabledMarks value %q", doc.mark)
		}
		source := replaceOnce(t, readFile(t, path), "italic", doc.mark)
		send("textDocument/didOpen", map[string]any{"textDocument": map[string]any{
			"uri": uri.String(), "text": source, "languageId": "terraform", "version": 1,
		}}, 0)
	}
	send("shutdown", nil, 2)
	send("exit", nil, 0)

	cmd := exec.CommandContext(t.Context(), "tflint", "--langserver", "--config="+filepath.Join(docs[0].root, ".tflint.hcl"))
	// Resolve TFLint first, then start the editor session without Terraform on PATH.
	t.Setenv("PATH", t.TempDir())
	t.Setenv("TF_DATA_DIR", t.TempDir())
	var stderr bytes.Buffer
	cmd.Dir, cmd.Stdin, cmd.Stderr = t.TempDir(), &input, &stderr
	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("tflint language server: %v\n%s", err, &stderr)
	}
	for len(output) > 0 {
		_, body, ok := bytes.Cut(output, []byte("\r\n\r\n"))
		if !ok {
			t.Fatalf("incomplete language-server response: %s", output)
		}
		var msg struct {
			Method string
			Params struct {
				URI         string
				Diagnostics []struct{ Message string }
			}
		}
		decoder := json.NewDecoder(bytes.NewReader(body))
		if err := decoder.Decode(&msg); err != nil {
			t.Fatal(err)
		}
		output = body[decoder.InputOffset():]
		if msg.Method == "textDocument/publishDiagnostics" {
			for _, diagnostic := range msg.Params.Diagnostics {
				if expected, ok := want[msg.Params.URI]; !ok || expected != diagnostic.Message {
					t.Fatalf("unexpected diagnostic for %s: %s", msg.Params.URI, diagnostic.Message)
				}
				delete(want, msg.Params.URI)
			}
		}
	}
	if len(want) > 0 {
		t.Fatalf("missing editor diagnostics: %v\n%s", want, &stderr)
	}
}
