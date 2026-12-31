// Package main checks generated APIs and prepares a versioned release.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/util/version"
)

const imageRepository = "ghcr.io/hupe1980/snowplane"

var (
	revisionRE = regexp.MustCompile(`^[a-f0-9]{40}$`)
	digestRE   = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
)

type identity struct {
	Tag      string `json:"tag"`
	Revision string `json:"revision"`
}

func (id identity) validate() error {
	v, err := version.ParseSemantic(id.Tag)
	if err != nil || "v"+v.String() != id.Tag || strings.Contains(id.Tag, "+") || len(id.Tag) > 128 {
		return fmt.Errorf("expected a canonical vMAJOR.MINOR.PATCH tag with optional prerelease")
	}
	if !revisionRE.MatchString(id.Revision) {
		return fmt.Errorf("expected a lowercase 40-hex source revision")
	}
	return nil
}

func (id identity) chartVersion() string   { return strings.TrimPrefix(id.Tag, "v") }
func (id identity) managerVersion() string { return "snowplane " + id.Tag + " " + id.Revision }

const (
	indexName     = "image-index.json"
	archiveName   = "manager.oci.tar"
	inventoryName = "inventory.json"
	supportName   = "support.json"
	bundleName    = "snowplane.yaml"
	checksumsName = "checksums.txt"
)

var (
	platforms = []string{"amd64", "arm64"}
	binaries  = []string{"tfimport-linux-amd64", "tfimport-linux-arm64", "tfimport-darwin-amd64", "tfimport-darwin-arm64"}
)

func versionFile(arch string) string { return "manager-linux-" + arch + ".version" }
func chartName(id identity) string   { return "snowplane-" + id.chartVersion() + ".tgz" }
func hashBytes(data []byte) string   { return fmt.Sprintf("sha256:%x", sha256.Sum256(data)) }

type artifact struct {
	Name      string `json:"name"`
	MediaType string `json:"mediaType"`
	Size      int64  `json:"size"`
	Digest    string `json:"digest"`
}

type inventory struct {
	identity
	Schema    int               `json:"schema"`
	Image     string            `json:"image"`
	Platforms map[string]string `json:"platforms"`
	Artifacts []artifact        `json:"artifacts"`
}

func platformDigests(data []byte) (map[string]string, error) {
	var idx struct {
		SchemaVersion int
		MediaType     string
		Manifests     []struct {
			Digest   string
			Platform struct{ OS, Architecture string }
		}
	}
	if err := json.Unmarshal(data, &idx); err != nil {
		return nil, err
	}
	if idx.SchemaVersion != 2 || idx.MediaType != "application/vnd.oci.image.index.v1+json" || len(idx.Manifests) != len(platforms) {
		return nil, errors.New("expected a dual-platform OCI image index")
	}
	result := make(map[string]string)
	for _, m := range idx.Manifests {
		if m.Platform.OS != "linux" || !slices.Contains(platforms, m.Platform.Architecture) || !digestRE.MatchString(m.Digest) {
			return nil, errors.New("invalid Linux manifest or digest")
		}
		for _, digest := range result {
			if digest == m.Digest {
				return nil, errors.New("identical platform manifest digests")
			}
		}
		result["linux/"+m.Platform.Architecture] = m.Digest
	}
	if len(result) != len(platforms) {
		return nil, errors.New("missing or duplicate OCI platform")
	}
	return result, nil
}

// The digest is independently computed by skopeo from the staged archive.
// Version files come from running each architecture with --network=none.
func inspect(id identity, dir, digest string) (inventory, error) {
	if err := id.validate(); err != nil {
		return inventory{}, err
	}
	data, err := os.ReadFile(filepath.Join(dir, indexName))
	if err != nil {
		return inventory{}, err
	}
	if hashBytes(data) != digest {
		return inventory{}, errors.New("OCI index digest mismatch")
	}
	digests, err := platformDigests(data)
	if err != nil {
		return inventory{}, err
	}
	if err := verifyOCI(filepath.Join(dir, archiveName), id, digest, digests); err != nil {
		return inventory{}, err
	}
	for _, arch := range platforms {
		output, err := os.ReadFile(filepath.Join(dir, versionFile(arch)))
		if err != nil {
			return inventory{}, err
		}
		if string(output) != id.managerVersion()+"\n" {
			return inventory{}, fmt.Errorf("manager version or revision mismatch for %s", arch)
		}
	}
	return inventory{identity: id, Schema: 1, Image: imageRepository + "@" + digest, Platforms: digests}, nil
}

func hashFile(dir, name, media string) (artifact, error) {
	p := filepath.Join(dir, name)
	st, err := os.Lstat(p)
	if err != nil {
		return artifact{}, err
	}
	if !st.Mode().IsRegular() || st.Size() == 0 {
		return artifact{}, fmt.Errorf("expected nonempty regular file %s", name)
	}
	f, err := os.Open(p)
	if err != nil {
		return artifact{}, err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return artifact{}, err
	}
	return artifact{Name: name, MediaType: media, Size: n, Digest: fmt.Sprintf("sha256:%x", h.Sum(nil))}, nil
}

func inventoryFiles(id identity) map[string]string {
	files := map[string]string{
		archiveName:   "application/x-tar",
		indexName:     "application/vnd.oci.image.index.v1+json",
		chartName(id): "application/gzip",
		supportName:   "application/json",
		bundleName:    "application/yaml",
	}
	for _, arch := range platforms {
		files[versionFile(arch)] = "text/plain"
	}
	for _, binary := range binaries {
		files[binary] = "application/octet-stream"
	}
	return files
}

func checkOrWrite(dir, name string, expected []byte, write bool) error {
	p := filepath.Join(dir, name)
	if !write {
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if !bytes.Equal(data, expected) {
			return fmt.Errorf("unexpected contents of %s", name)
		}
		return nil
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(expected)
	return errors.Join(err, f.Close())
}

func stage(id identity, dir, digest string) error {
	image, err := inspect(id, dir, digest)
	if err != nil {
		return err
	}
	if err := packageChart(id, dir, digest); err != nil {
		return err
	}
	if err := image.check(dir, true); err != nil {
		return err
	}
	return verify(id, dir, digest)
}

func verify(id identity, dir, digest string) error {
	image, err := inspect(id, dir, digest)
	if err != nil {
		return err
	}
	return image.check(dir, false)
}

func (inv inventory) check(dir string, write bool) error {
	expected := inventoryFiles(inv.identity)
	if !write {
		files, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		if len(files) != len(expected)+2 {
			return errors.New("incomplete or unexpected release inventory")
		}
		for _, entry := range files {
			if !entry.Type().IsRegular() || (expected[entry.Name()] == "" && entry.Name() != inventoryName && entry.Name() != checksumsName) {
				return fmt.Errorf("unexpected artifact %s", entry.Name())
			}
		}
	}
	if err := checkChart(inv.identity, dir, inv.Image, write); err != nil {
		return err
	}
	kinds, err := schemaKinds(".")
	if err != nil {
		return err
	}
	if err := checkSupport(inv.identity, dir, kinds, write); err != nil {
		return err
	}

	var checksums strings.Builder
	names := make([]string, 0, len(expected))
	for name := range expected {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		file, err := hashFile(dir, name, expected[name])
		if err != nil {
			return err
		}
		fmt.Fprintf(&checksums, "%s  %s\n", strings.TrimPrefix(file.Digest, "sha256:"), name)
		inv.Artifacts = append(inv.Artifacts, file)
	}
	if err := checkOrWrite(dir, checksumsName, []byte(checksums.String()), write); err != nil {
		return err
	}
	checks, err := hashFile(dir, checksumsName, "text/plain")
	if err != nil {
		return err
	}
	inv.Artifacts = append(inv.Artifacts, checks)
	slices.SortFunc(inv.Artifacts, func(a, b artifact) int { return strings.Compare(a.Name, b.Name) })
	body, err := json.MarshalIndent(inv, "", "  ")
	if err != nil {
		return err
	}
	return checkOrWrite(dir, inventoryName, append(body, '\n'), write)
}
