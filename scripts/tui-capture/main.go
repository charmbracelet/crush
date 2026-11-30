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
	"time"

	"github.com/charmbracelet/x/xpty"
)

func main() {
	out := flag.String("out", "capture.ansi", "output file for raw ANSI")
	secs := flag.Int("secs", 5, "seconds to capture")
	width := flag.Int("w", 110, "terminal width")
	height := flag.Int("h", 34, "terminal height")
	dir := flag.String("dir", "", "working directory")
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

	time.Sleep(time.Duration(*secs) * time.Second)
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

func killProcessTree(pid int) {
	if runtime.GOOS == "windows" {
		// opencode and other TUIs may spawn a background server.
		_ = exec.Command("taskkill", "/PID", fmt.Sprint(pid), "/T", "/F").Run()
		return
	}
	_ = exec.Command("kill", "-TERM", fmt.Sprint(pid)).Run()
}
