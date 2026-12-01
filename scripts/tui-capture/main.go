// Command capture records raw ANSI output from an interactive TUI using a
// pseudo-terminal. It is a utility for TUI comparison and validation.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/charmbracelet/x/xpty"
)

func main() {
	out := flag.String("out", "capture.ansi", "output file for raw ANSI")
	secs := flag.Int("secs", 5, "seconds to capture")
	width := flag.Int("w", 110, "terminal width")
	height := flag.Int("h", 34, "terminal height")
	dir := flag.String("dir", "", "working directory")
	keys := flag.String("keys", "", "comma-separated keys sent after startup, e.g. ctrl+l,/")
	settle := flag.Duration("settle", 2*time.Second, "time to wait for the first frame before sending -keys")
	flag.Parse()

	args := flag.Args()
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: capture -out FILE [-- CMD ARGS...]")
		os.Exit(2)
	}
	setUTF8CodePage()

	pt, err := xpty.NewPty(*width, *height)
	if err != nil {
		fmt.Fprintln(os.Stderr, "pty:", err)
		os.Exit(1)
	}
	defer pt.Close() //nolint:errcheck

	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = *dir
	cmd.Env = append(os.Environ(),
		"TERM=xterm-256color",
		"COLORTERM=truecolor",
		"NO_COLOR=",
	)
	if err := pt.Start(cmd); err != nil {
		fmt.Fprintln(os.Stderr, "start:", err)
		os.Exit(1)
	}

	var buf bytes.Buffer
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(&buf, pt)
		close(done)
	}()

	elapsed := time.Duration(*secs) * time.Second
	if *keys != "" {
		// Let the TUI settle on its initial screen before driving it.
		// Capability probes can delay the first frame well past 2s on
		// some terminals, so this is configurable.
		time.Sleep(*settle)
		elapsed -= *settle
		for _, key := range strings.Split(*keys, ",") {
			if _, err := pt.Write(keyBytes(strings.TrimSpace(key))); err != nil {
				fmt.Fprintln(os.Stderr, "write key:", err)
				break
			}
			time.Sleep(500 * time.Millisecond)
			elapsed -= 500 * time.Millisecond
		}
	}
	if elapsed > 0 {
		time.Sleep(elapsed)
	}
	if cmd.Process != nil {
		killProcessTree(cmd.Process.Pid)
	}
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
	}

	if err := os.WriteFile(*out, buf.Bytes(), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write:", err)
		os.Exit(1)
	}
	fmt.Printf("captured %d bytes -> %s\n", buf.Len(), *out)
}

// keyBytes maps the small key vocabulary used by -keys to terminal input.
func keyBytes(key string) []byte {
	switch strings.ToLower(key) {
	case "ctrl+l":
		return []byte{0x0c}
	case "ctrl+p":
		return []byte{0x10}
	case "ctrl+c":
		return []byte{0x03}
	case "enter", "return":
		return []byte{'\r'}
	case "esc", "escape":
		return []byte{0x1b}
	case "tab":
		return []byte{'\t'}
	case "up":
		return []byte("\x1b[A")
	case "down":
		return []byte("\x1b[B")
	default:
		return []byte(key)
	}
}

func killProcessTree(pid int) {
	if runtime.GOOS == "windows" {
		// opencode and other TUIs may spawn a background server.
		_ = exec.Command("taskkill", "/PID", fmt.Sprint(pid), "/T", "/F").Run()
		return
	}
	// SIGTERM lets a TUI draw its farewell screen into the stream,
	// which then becomes the captured final frame. SIGKILL leaves the
	// last interactive frame intact.
	_ = exec.Command("kill", "-KILL", fmt.Sprint(pid)).Run()
}
