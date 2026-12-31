//go:build windows

package fsext

import (
	"path/filepath"

	"golang.org/x/sys/windows"
)

// diskName returns the name a directory entry is stored under, expanding an
// 8.3 short name such as RUNNER~1, so paths compare equal to what other
// programs report. It returns part unchanged when the lookup fails.
func diskName(dir, part string) string {
	name, err := windows.UTF16PtrFromString(filepath.Join(dir, part))
	if err != nil {
		return part
	}
	var data windows.Win32finddata
	h, err := windows.FindFirstFile(name, &data)
	if err != nil {
		return part
	}
	_ = windows.FindClose(h)
	return windows.UTF16ToString(data.FileName[:])
}
