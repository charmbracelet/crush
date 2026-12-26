// Package hostid tells processes of one user on one machine from any others.
package hostid

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/user"
	"strconv"
	"sync"

	"github.com/denisbrodbeck/machineid"
)

var machine = sync.OnceValue(func() string {
	id, _ := machineid.ID()
	if id == "" {
		// Most containers have no ID, but Linux gives itself one on every boot.
		boot, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
		id = string(boot)
	}
	return id
})

// Get returns an ID that only processes the current user runs on this
// machine share, or "" if the machine has no ID of its own. It is a hash, so
// it names neither. Anyone on the machine can work it out, so it proves
// nothing about who a process belongs to.
func Get() string {
	id := machine()
	if id == "" {
		return ""
	}
	// Containers and cloned machines can share a machine ID but seldom a
	// name. A name can change while Crush runs, so it is read every time.
	name, _ := os.Hostname()
	uid := strconv.Itoa(os.Getuid()) // -1 on Windows
	if u, err := user.Current(); err == nil {
		uid = u.Uid
	}
	mac := hmac.New(sha256.New, []byte(id))
	fmt.Fprintf(mac, "crush-server\x00%s\x00%s", name, uid)
	return hex.EncodeToString(mac.Sum(nil))
}
