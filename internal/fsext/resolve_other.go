//go:build !windows

package fsext

// diskName returns part; only Windows stores entries under a second name.
func diskName(_, part string) string { return part }
