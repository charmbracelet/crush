//go:build windows

package main

import "golang.org/x/sys/windows"

// setUTF8CodePage forces ConPTY to inherit a UTF-8 code page so Unicode glyphs
// emitted by the TUI survive the capture.
func setUTF8CodePage() {
	_ = windows.SetConsoleOutputCP(65001)
}
