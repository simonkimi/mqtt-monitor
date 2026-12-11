//go:build !windows

package main

// Go's portable net.Interface does not expose the adapter's physical medium.
func interfaceType(_ int) string { return "未知" }
