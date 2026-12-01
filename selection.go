package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/terraform-linters/tflint-plugin-sdk/hclext"
	"github.com/terraform-linters/tflint-plugin-sdk/tflint"
)

const (
	providerAddress = "registry.terraform.io/cysp/contentful"
	resourceName    = "contentful_content_type"
)

// TFLint ranges are relative to the host's original working directory.
// The language server can change roots after the plugin process starts.
func lintRoot(runner tflint.Runner) (string, error) {
	// A matching root has a resource declaration. If only a child matches,
	// the root necessarily has a module call.
	content, err := runner.GetModuleContent(&hclext.BodySchema{Blocks: []hclext.BlockSchema{
		{Type: "resource", LabelNames: []string{"type", "name"}}, {Type: "module", LabelNames: []string{"name"}},
	}}, &tflint.GetModuleContentOption{ModuleCtx: tflint.RootModuleCtxType, ExpandMode: tflint.ExpandModeNone})
	if err != nil {
		return "", err
	}
	if len(content.Blocks) == 0 {
		return "", errors.New("cannot locate the Terraform lint root")
	}
	dir := filepath.Dir(content.Blocks[0].DefRange.Filename)
	if filepath.IsAbs(dir) {
		return dir, nil
	}
	original, err := runner.GetOriginalwd()
	if err != nil {
		return "", err
	}
	return filepath.Join(original, dir), nil
}

func selectedRelease(runner tflint.Runner) (bool, error) {
	root, err := lintRoot(runner)
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "terraform", "version", "-json")
	cmd.Dir = root
	data, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return false, fmt.Errorf("reading Terraform provider selection in %s: %w", root, ctx.Err())
		}
		return false, fmt.Errorf("%s in %s: %w", cmd, root, err)
	}
	var version struct {
		Selections map[string]string `json:"provider_selections"`
	}
	if err := json.Unmarshal(data, &version); err != nil {
		return false, fmt.Errorf("decoding %s in %s: %w", cmd, root, err)
	}
	selected := version.Selections[providerAddress]
	if selected == "" {
		return false, errors.New("missing cysp/contentful provider selection: restore .terraform.lock.hcl or run terraform init in the lint root")
	}
	return selected == "0.3.1", nil
}
