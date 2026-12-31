package main

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// Validate the exported OCI graph before trusting a chart or inventory. Only
// small JSON descriptors are retained in memory. Layers are hashed in place.
func verifyOCI(path string, id identity, digest string, platforms map[string]string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	tr := tar.NewReader(file)
	var root []byte
	blobs := map[string][]byte{}
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if header.Typeflag == tar.TypeDir {
			continue
		}
		if header.Typeflag != tar.TypeReg {
			return errors.New("unexpected link or special file in OCI archive")
		}
		name := strings.TrimPrefix(header.Name, "./")
		if name == "index.json" {
			if root != nil || header.Size > 1<<20 {
				return errors.New("duplicate or oversized OCI index")
			}
			root, err = io.ReadAll(io.LimitReader(tr, 1<<20))
			if err != nil {
				return err
			}
			continue
		}
		hash, ok := strings.CutPrefix(name, "blobs/sha256/")
		if !ok {
			continue
		}
		key := "sha256:" + hash
		if _, exists := blobs[key]; exists || !digestRE.MatchString(key) {
			return errors.New("invalid or duplicate OCI blob name")
		}
		h := sha256.New()
		var data []byte
		if header.Size <= 1<<20 {
			data, err = io.ReadAll(io.TeeReader(tr, h))
		} else {
			_, err = io.Copy(h, tr)
		}
		if err != nil {
			return err
		}
		if fmt.Sprintf("%x", h.Sum(nil)) != hash {
			return errors.New("corrupt OCI blob")
		}
		blobs[key] = data
	}
	// BuildKit exports either the index itself or one layout descriptor
	// pointing to the multi-platform index.
	if hashBytes(root) != digest {
		var layout struct{ Manifests []struct{ Digest string } }
		if json.Unmarshal(root, &layout) != nil || len(layout.Manifests) != 1 || layout.Manifests[0].Digest != digest || blobs[digest] == nil {
			return errors.New("OCI archive does not contain the expected image index")
		}
	}
	type descriptor struct{ Digest string }
	for platform, manifest := range platforms {
		var m struct {
			Config descriptor
			Layers []descriptor
		}
		if json.Unmarshal(blobs[manifest], &m) != nil || len(m.Layers) == 0 {
			return fmt.Errorf("missing manifest or layers for %s", platform)
		}
		for _, layer := range m.Layers {
			if _, ok := blobs[layer.Digest]; !ok {
				return fmt.Errorf("missing layer for %s", platform)
			}
		}
		var config struct {
			OS, Architecture string
			Config           struct{ Labels map[string]string }
		}
		if json.Unmarshal(blobs[m.Config.Digest], &config) != nil ||
			config.OS+"/"+config.Architecture != platform ||
			config.Config.Labels["org.opencontainers.image.version"] != id.Tag ||
			config.Config.Labels["org.opencontainers.image.revision"] != id.Revision {
			return fmt.Errorf("image label or platform mismatch for %s", platform)
		}
	}
	return nil
}
