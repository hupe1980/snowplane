//go:build !linux && !darwin

package main

import "errors"

func readSnapshot(string) ([]byte, error) { return nil, errors.ErrUnsupported }
func stageFile(int, string, []byte) error { return errors.ErrUnsupported }
func publish(string, []byte, []byte, func(int, string, []byte) error) error {
	return errors.ErrUnsupported
}
