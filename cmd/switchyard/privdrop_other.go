//go:build !unix

package main

func dropToOwner(dbPath, dir string) error { return nil }
