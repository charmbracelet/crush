//go:build windows

package sdk

import "golang.org/x/sys/windows"

// currentUserID returns the SID of the user that owns the current process,
// or "" if it cannot be read.
func currentUserID() string {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return ""
	}
	return tu.User.Sid.String()
}
