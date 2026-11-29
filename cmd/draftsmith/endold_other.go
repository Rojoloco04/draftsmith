//go:build !windows

package main

import "errors"

func endOldCopy(addr string) error { return errors.New("not supported on this system") }
