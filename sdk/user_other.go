//go:build !windows

package sdk

import (
	"os"
	"strconv"
)

// currentUserID returns the uid of the current process.
func currentUserID() string {
	return strconv.Itoa(os.Getuid())
}
