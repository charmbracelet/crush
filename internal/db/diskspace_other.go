//go:build !(linux || darwin || freebsd)

package db

func freeBytes(string) (uint64, bool) { return 0, false }
