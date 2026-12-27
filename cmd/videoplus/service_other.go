//go:build !windows

package main

// serveAsService reports false: only Windows needs a program to know it is a service.
func serveAsService() (bool, error) { return false, nil }
