//go:build darwin || linux

package main

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// Resolve every parent component without following symlinks. All later
// operations use the descriptor, including the final exclusive rename.
func openParent(path string) (int, string, error) {
	parent, name := filepath.Split(path)
	if name == "" || name == "." || name == ".." {
		return -1, "", os.ErrInvalid
	}
	start := "."
	if filepath.IsAbs(path) {
		start = "/"
	}
	const flags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	fd, err := unix.Open(start, flags, 0)
	if err != nil {
		return -1, "", err
	}
	for _, part := range strings.Split(parent, "/") {
		if part == "" || part == "." {
			continue
		}
		next, err := unix.Openat(fd, part, flags, 0)
		_ = unix.Close(fd)
		if err != nil {
			return -1, "", err
		}
		fd = next
	}
	return fd, name, nil
}

func readSnapshot(path string) ([]byte, error) {
	parent, name, err := openParent(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = unix.Close(parent) }()
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "state")
	defer func() { _ = f.Close() }()
	before, err := f.Stat()
	if err != nil || !before.Mode().IsRegular() {
		return nil, os.ErrInvalid
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	after, err := f.Stat()
	if err != nil || before.Size() != int64(len(data)) || after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		return nil, os.ErrInvalid
	}
	return data, nil
}

func stageFile(dir int, name string, data []byte) (err error) {
	fd, err := unix.Openat(dir, name, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), name)
	defer func() { err = errors.Join(err, f.Close()) }()
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil || info.Mode().Perm() != 0600 || info.Size() != int64(len(data)) {
		return os.ErrInvalid
	}
	actual := make([]byte, len(data))
	if _, err := f.ReadAt(actual, 0); err != nil {
		return err
	}
	if !bytes.Equal(actual, data) {
		return errors.New("publication verification failed")
	}
	return nil
}

// An existing target (including a link to the input) always wins. No check
// followed by a replacing rename and no cross-filesystem copy fallback.
func publish(out string, report, docs []byte, write func(int, string, []byte) error) error {
	parent, dest, err := openParent(out)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(parent) }()
	stage := ".tfimport-" + rand.Text()
	if err := unix.Mkdirat(parent, stage, 0700); err != nil {
		return err
	}
	published := false
	defer func() {
		if !published {
			_ = unix.Unlinkat(parent, stage, unix.AT_REMOVEDIR)
		}
	}()
	dir, err := unix.Openat(parent, stage, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(dir) }()
	defer func() {
		if !published {
			_ = unix.Unlinkat(dir, "report.json", 0)
			_ = unix.Unlinkat(dir, "manifests.yaml", 0)
		}
	}()
	var info unix.Stat_t
	if err := unix.Fstat(dir, &info); err != nil || info.Mode&0777 != 0700 {
		return os.ErrInvalid
	}
	if err := write(dir, "report.json", report); err != nil {
		return err
	}
	if err := write(dir, "manifests.yaml", docs); err != nil {
		return err
	}
	var current unix.Stat_t
	if err := unix.Fstatat(parent, stage, &current, unix.AT_SYMLINK_NOFOLLOW); err != nil || current.Ino != info.Ino || current.Dev != info.Dev {
		return os.ErrInvalid
	}
	if err := renameExclusive(parent, stage, dest); err != nil {
		return err
	}
	published = true
	return nil
}
