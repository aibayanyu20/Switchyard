//go:build !linux

package main

// The agent runs on Linux only; these stubs let it build and test elsewhere.

func diskRoot() (total, used int64, ok bool) { return 0, 0, false }

func unameMachine() string { return "" }
