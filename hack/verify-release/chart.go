package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"sigs.k8s.io/yaml"
)

func helm(args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "helm", args...)
	cmd.Stderr = os.Stderr
	return cmd.Output()
}

func packageChart(id identity, dir, digest string) error {
	tmp, err := os.MkdirTemp("", "snowplane-chart-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	src := filepath.Join(tmp, "snowplane")
	if err := os.CopyFS(src, os.DirFS("charts/snowplane")); err != nil {
		return err
	}
	path := filepath.Join(src, "values.yaml")
	values, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	// Preserve comments and all other defaults. The render check below
	// independently confirms the packaged deployment selects this digest.
	values = bytes.Replace(values, []byte(`  digest: ""`), []byte(`  digest: "`+digest+`"`), 1)
	if err := os.WriteFile(path, values, 0o600); err != nil {
		return err
	}
	if _, err := helm("package", src, "--version", id.chartVersion(), "--app-version", id.chartVersion(), "--destination", tmp); err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(tmp, chartName(id)))
	if err != nil {
		return err
	}
	return checkOrWrite(dir, chartName(id), data, true)
}

func checkChart(id identity, dir, image string, write bool) error {
	path := filepath.Join(dir, chartName(id))
	if err := checkChartSchemas(path); err != nil {
		return err
	}
	data, err := helm("show", "chart", path)
	if err != nil {
		return err
	}
	var meta struct{ Name, Version, AppVersion string }
	if err := yaml.Unmarshal(data, &meta); err != nil {
		return err
	}
	if meta.Name != "snowplane" || meta.Version != id.chartVersion() || meta.AppVersion != id.chartVersion() {
		return errors.New("unexpected chart metadata")
	}
	rendered, err := helm("template", "snowplane", path, "--namespace", "snowplane-system", "--include-crds", "--kube-version", "1.35.0")
	if err != nil {
		return err
	}
	if bytes.Count(rendered, []byte(`image: "`+image+`"`)) != 1 {
		return errors.New("rendered image must match the verified OCI digest")
	}
	return checkOrWrite(dir, bundleName, rendered, write)
}

func checkChartSchemas(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer func() { _ = gz.Close() }()
	reader := tar.NewReader(gz)
	files, err := os.ReadDir(sourceCRDs)
	if err != nil {
		return err
	}
	remaining := make(map[string]bool, len(files))
	for _, entry := range files {
		remaining[entry.Name()] = true
	}
	for {
		hdr, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name, ok := strings.CutPrefix(hdr.Name, "snowplane/crds/")
		if !ok {
			continue
		}
		if !remaining[name] || hdr.Typeflag != tar.TypeReg {
			return fmt.Errorf("unrecognized CRD %q in package", name)
		}
		want, err := os.ReadFile(filepath.Join(sourceCRDs, name))
		if err != nil {
			return err
		}
		got, err := io.ReadAll(io.LimitReader(reader, int64(len(want)+1)))
		if err != nil {
			return err
		}
		if !bytes.Equal(got, want) {
			return fmt.Errorf("packaged schema drift for %s", name)
		}
		delete(remaining, name)
	}
	if len(remaining) != 0 {
		return fmt.Errorf("missing %d packaged CRDs", len(remaining))
	}
	return nil
}
