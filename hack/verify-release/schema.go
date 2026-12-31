package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"sigs.k8s.io/yaml"
)

const (
	sourceCRDs = "config/crd/bases"
	chartCRDs  = "charts/snowplane/crds"
	apiPath    = "api/v1alpha1"
)

// Rebuild without copying either set of manifests or any generated Go inputs.
func verifySchemas() error {
	tmp, err := os.MkdirTemp("", "snowplane-api-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	files := []string{"go.mod", "go.sum", "hack/gen-accessors/main.go"}
	entries, err := os.ReadDir(apiPath)
	if err != nil {
		return err
	}
	for _, e := range entries {
		n := e.Name()
		if strings.HasSuffix(n, ".go") && !strings.HasSuffix(n, "_test.go") && !strings.HasPrefix(n, "zz_generated") {
			files = append(files, filepath.Join(apiPath, n))
		}
	}
	for _, src := range files {
		content, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		dst := filepath.Join(tmp, src)
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(dst, content, 0o600); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	for _, args := range [][]string{
		{"run", "hack/gen-accessors/main.go"},
		{"tool", "controller-gen", "object", "paths=./api/v1alpha1"},
		{"tool", "controller-gen", "crd", "paths=./api/...", "output:crd:artifacts:config=" + sourceCRDs},
	} {
		cmd := exec.CommandContext(ctx, "go", args...)
		cmd.Dir = tmp
		cmd.Env = append(os.Environ(), "GOWORK=off")
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("regenerating %v: %w\n%s", args, err, out)
		}
	}
	if err := compareSchemas(tmp, "."); err != nil {
		return fmt.Errorf("run just generate sync-crds and remove any obsolete files: %w", err)
	}
	kinds, err := schemaKinds(tmp)
	if err != nil {
		return err
	}
	fmt.Printf("Verified %d CRDs in each tree and all generated Go files.\n", len(kinds))
	return nil
}

func schemaKinds(root string) ([]string, error) {
	files, err := os.ReadDir(filepath.Join(root, sourceCRDs))
	if err != nil {
		return nil, err
	}
	var kinds []string
	for _, f := range files {
		data, err := os.ReadFile(filepath.Join(root, sourceCRDs, f.Name()))
		if err != nil {
			return nil, err
		}
		var crd struct {
			Spec struct{ Names struct{ Kind string } }
		}
		if err := yaml.Unmarshal(data, &crd); err != nil {
			return nil, err
		}
		kinds = append(kinds, crd.Spec.Names.Kind)
	}
	slices.Sort(kinds)
	registry, err := os.ReadFile(filepath.Join(root, apiPath, "zz_generated_fieldexport_kinds.go"))
	if err != nil {
		return nil, err
	}
	kindLine := regexp.MustCompile("(?m)^\\s*\"([A-Za-z0-9]+)\",$")
	names := []string{"FieldExport", "ProviderConfig"}
	for _, match := range kindLine.FindAllSubmatch(registry, -1) {
		names = append(names, string(match[1]))
	}
	slices.Sort(names)
	if !slices.Equal(names, kinds) || len(slices.Compact(names)) != len(kinds) {
		return nil, errors.New("FieldExport kind registry differs from generated CRDs")
	}
	return kinds, nil
}

func compareSchemas(expected, actual string) error {
	var failures []error
	for _, dir := range []string{sourceCRDs, chartCRDs, apiPath} {
		src := sourceCRDs
		if dir == apiPath {
			src = apiPath
		}
		from := filepath.Join(expected, src)
		to := filepath.Join(actual, dir)
		want, err := os.ReadDir(from)
		if err != nil {
			return err
		}
		got, err := os.ReadDir(to)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		names := make(map[string]bool)
		for _, e := range want {
			if dir == apiPath && !strings.HasPrefix(e.Name(), "zz_generated") {
				continue
			}
			names[e.Name()] = true
		}
		for _, e := range got {
			n := e.Name()
			if dir == apiPath && !strings.HasPrefix(n, "zz_generated") {
				continue
			}
			path := filepath.Join(to, n)
			if !names[n] || !e.Type().IsRegular() {
				failures = append(failures, fmt.Errorf("unexpected file %s", path))
				continue
			}
			delete(names, n)
			a, err := os.ReadFile(filepath.Join(from, n))
			if err != nil {
				return err
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if !bytes.Equal(a, b) {
				failures = append(failures, fmt.Errorf("stale file %s", path))
			}
		}
		for _, entry := range want {
			if names[entry.Name()] {
				failures = append(failures, fmt.Errorf("missing file %s", filepath.Join(to, entry.Name())))
			}
		}
	}
	return errors.Join(failures...)
}
