//go:build !windows

package main

import "context"

// serveAsService reports false: only Windows needs a program to know it is a service.
func serveAsService(func(context.Context) error) (bool, error) { return false, nil }
