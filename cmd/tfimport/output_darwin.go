package main

import "golang.org/x/sys/unix"

func renameExclusive(parent int, source, dest string) error {
	return unix.RenameatxNp(parent, source, parent, dest, unix.RENAME_EXCL)
}
