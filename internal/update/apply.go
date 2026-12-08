package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/lock"
	"github.com/charmbracelet/x/ansi"
)

// downloadURL is where release assets are downloaded from. It is a
// variable so tests can point it at a local server.
var downloadURL = "https://github.com/charmbracelet/crush/releases/download"

// cacheDir is the cache directory every Crush of the user shares. It holds
// the lock that keeps updates apart, and the downloads and logs of the
// update that holds it. It is a variable so tests can keep both out of the
// user's cache.
var cacheDir = config.GlobalCacheDir

// lockWait bounds the wait for another update. A lock held longer is taken
// to be stuck: a program the other update started can inherit the lock and
// outlive it. It is a variable so tests can shorten it.
var lockWait = 30 * time.Minute

// Progress reports how an update is going.
type Progress struct {
	// Status describes the current step, or is the last line the package
	// manager printed.
	Status string
	// Fraction is how much of the download is done, from 0 to 1, or -1
	// when it is not known.
	Fraction float64
}

// ApplyOptions configures [Apply].
type ApplyOptions struct {
	// Progress, when set, is called as the update moves along.
	Progress func(Progress)
	// Terminal is true when the update may use the terminal, as crush
	// update does: sudo can ask for a password, and commands print
	// straight to it. Otherwise sudo must already be able to run without
	// asking (see [SudoReady]), and the output only feeds Progress.
	Terminal bool
	// Stdin, Stdout, and Stderr are the terminal, when it is not the
	// standard streams of the process.
	Stdin          io.Reader
	Stdout, Stderr io.Writer
}

// Apply updates Crush to version with m.
func Apply(ctx context.Context, m Method, version string, opts ApplyOptions) error {
	if !m.Automatic() {
		return errors.New(m.Manual)
	}
	version = strings.TrimPrefix(version, "v")
	report := throttle(opts.Progress)
	held, release, waited, err := lockUpdates(ctx, report)
	if err != nil {
		return err
	}
	defer release()
	work, err := workDir(held != nil)
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	if waited {
		// The other Crush may have installed this version already.
		if installed, err := InstalledVersion(ctx, m.Target()); err == nil && !Newer(version, installed) {
			return nil
		}
	}
	j := job{m: m, opts: opts, report: report, work: work, held: held}
	if len(m.Steps) == 0 {
		return j.installBinary(ctx, version)
	}
	for _, step := range m.Steps {
		if err := j.run(ctx, step, strings.Join(step, " ")); err != nil {
			return err
		}
	}
	return nil
}

// job is an update under way.
type job struct {
	m      Method
	opts   ApplyOptions
	report func(Progress)
	// work holds the downloads and logs of the update.
	work string
	// held is the update lock, or nil without one. The commands the update
	// runs inherit it, so it stays held until they finish even when Crush
	// quits first.
	held *os.File
}

// Verify checks that the Crush the update replaced reports version now.
// Package managers can finish without installing anything when they do
// not have the release yet. A Crush that cannot tell its version is given
// the benefit of the doubt.
func Verify(ctx context.Context, m Method, version string) error {
	version = strings.TrimPrefix(version, "v")
	installed, err := InstalledVersion(ctx, m.Target())
	if err != nil || !Newer(version, installed) {
		return nil
	}
	if len(m.Steps) == 0 {
		return fmt.Errorf("the update finished, but Crush is still v%s", installed)
	}
	return fmt.Errorf("%s finished, but Crush is still v%s. The new version may not be available with %s yet", m.Name, installed, m.Name)
}

// lockUpdates keeps Crush processes from installing an update at the same
// time, as several windows started together with automatic updates would:
// package managers refuse to run twice, or trip over each other. It
// returns the locked file, and whether it had to wait for another update
// to get it. When the lock cannot be made, or stays held past lockWait,
// the update goes ahead without it, and the file is nil.
func lockUpdates(ctx context.Context, report func(Progress)) (held *os.File, release func(), waited bool, err error) {
	none := func() {}
	dir := cacheDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, none, false, nil
	}
	path := filepath.Join(dir, "update.lock")
	held, release, err = lock.TryFileHandle(path)
	if !errors.Is(err, lock.ErrContended) {
		if err != nil {
			return nil, none, false, nil
		}
		return held, release, false, nil
	}
	report(Progress{Status: "Waiting for another Crush to finish updating", Fraction: -1})
	waitCtx, cancel := context.WithTimeout(ctx, lockWait)
	defer cancel()
	held, release, err = lock.FileHandle(waitCtx, path)
	switch {
	case err == nil:
		return held, release, true, nil
	case ctx.Err() == nil:
		return nil, none, true, nil
	default:
		return nil, nil, true, fmt.Errorf("waiting for another update: %w", err)
	}
}

// workDir makes the directory an update keeps its downloads and logs in.
// Under the update lock it is always the same one, in Crush's cache,
// emptied first: an update cut short because Crush quit or crashed leaves
// its files there, and the lock keeps other Crush processes out of it.
// Without the lock it is a new temporary directory.
func workDir(locked bool) (string, error) {
	if locked {
		dir := filepath.Join(cacheDir(), "update")
		if err := os.RemoveAll(dir); err == nil {
			if err := os.MkdirAll(dir, 0o700); err == nil {
				return dir, nil
			}
		}
	}
	return os.MkdirTemp("", "crush-update-*")
}

// throttle drops download progress that moved less than a percent, so a
// fast download does not flood the caller.
func throttle(fn func(Progress)) func(Progress) {
	if fn == nil {
		return func(Progress) {}
	}
	last := Progress{Fraction: -1}
	return func(p Progress) {
		if p.Status == last.Status && p.Fraction > 0 && p.Fraction < 1 && p.Fraction-last.Fraction < 0.01 {
			return
		}
		last = p
		fn(p)
	}
}

// run runs one update command, with sudo when the method needs root.
func (j job) run(ctx context.Context, step []string, label string) error {
	m, opts, report := j.m, j.opts, j.report
	args := step
	if m.Root {
		sudo := []string{"sudo"}
		if !opts.Terminal {
			sudo = append(sudo, "-n")
		}
		args = append(sudo, step...)
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	// Crush never kills an update command: a package manager stopped
	// halfway can leave its database locked or half written. Ctrl+C in the
	// terminal reaches the command, which stops cleanly on its own.
	cmd.Cancel = nil
	cmd.Env = append(os.Environ(), m.Env...)
	inherit(cmd, j.held)
	report(Progress{Status: label, Fraction: -1})
	if opts.Terminal {
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if opts.Stdin != nil {
			cmd.Stdin = opts.Stdin
		}
		if opts.Stdout != nil {
			cmd.Stdout = opts.Stdout
		}
		if opts.Stderr != nil {
			cmd.Stderr = opts.Stderr
		}
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%s: %w", label, err)
		}
		return nil
	}

	// A package manager may outlive Crush, so it must not depend on it:
	// its output goes to a file rather than a pipe, which would break when
	// Crush quits, and it runs away from the terminal, which hangs up
	// everything on it when it closes. sudo keys the password it remembers
	// to the terminal, so a command run with sudo stays on it.
	if !m.Root {
		detach(cmd)
	}
	log, err := os.CreateTemp(j.work, "*.log")
	if err != nil {
		return err
	}
	defer log.Close()
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("%s: %w", label, err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			if err == nil {
				return nil
			}
			if line := lastLine(log.Name()); line != "" {
				return fmt.Errorf("%s: %s", label, line)
			}
			return fmt.Errorf("%s: %w", label, err)
		case <-tick.C:
			if line := lastLine(log.Name()); line != "" {
				report(Progress{Status: line, Fraction: -1})
			}
		}
	}
}

// lastLine returns the last line of output in the file at path, without
// styling. Progress bars redraw a line with carriage returns, so only the
// text after the last one counts.
func lastLine(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	const tail = 8 << 10
	if info, err := f.Stat(); err == nil && info.Size() > tail {
		_, _ = f.Seek(-tail, io.SeekEnd)
	}
	data, _ := io.ReadAll(f)
	lines := strings.FieldsFunc(string(data), func(r rune) bool { return r == '\n' || r == '\r' })
	for _, line := range slices.Backward(lines) {
		if line := strings.TrimSpace(ansi.Strip(line)); line != "" {
			return line
		}
	}
	return ""
}

// installBinary downloads the release archive for this platform, checks
// it against the release checksums, and puts its binary in place of the
// executable.
func (j job) installBinary(ctx context.Context, version string) error {
	m, report := j.m, j.report
	name := archiveName(version, runtime.GOOS, runtime.GOARCH)
	base := downloadURL + "/v" + version + "/"

	report(Progress{Status: "Downloading " + name, Fraction: 0})
	var sums bytes.Buffer
	if err := download(ctx, base+"checksums.txt", &sums, nil); err != nil {
		return err
	}
	want, ok := checksum(sums.String(), name)
	if !ok {
		return fmt.Errorf("the release has no build for %s/%s", runtime.GOOS, runtime.GOARCH)
	}

	archive, err := os.Create(filepath.Join(j.work, name))
	if err != nil {
		return err
	}
	defer archive.Close()
	hash := sha256.New()
	err = download(ctx, base+name, io.MultiWriter(archive, hash), func(f float64) {
		report(Progress{Status: "Downloading " + name, Fraction: f})
	})
	if err != nil {
		return err
	}
	if got := hex.EncodeToString(hash.Sum(nil)); got != want {
		return fmt.Errorf("the download of %s is corrupt: its checksum does not match the release", name)
	}

	report(Progress{Status: "Installing", Fraction: -1})
	// Without root the new binary is written next to the old one, so the
	// final rename cannot fail halfway across file systems.
	dir := filepath.Dir(m.Executable)
	if m.Root {
		dir = ""
	} else if j.held != nil {
		// An update cut short between unpacking and renaming leaves its
		// binary here. Under the lock, no other update is writing one.
		stale, _ := filepath.Glob(filepath.Join(dir, unpackedPattern))
		for _, f := range stale {
			_ = os.Remove(f)
		}
	}
	bin, err := extract(archive.Name(), strings.HasSuffix(name, ".zip"), dir)
	if err != nil {
		return err
	}
	defer os.Remove(bin)
	if m.Root {
		install := []string{"sh", "-c", `install -m 0755 "$1" "$2.new" && mv -f "$2.new" "$2"`, "sh", bin, m.Executable}
		return j.run(ctx, install, "Installing")
	}
	return replace(bin, m.Executable)
}

// archiveName is the name of the release archive for a platform.
func archiveName(version, goos, goarch string) string {
	arch := goarch
	switch goarch {
	case "amd64":
		arch = "x86_64"
	case "386":
		arch = "i386"
	case "arm":
		arch = "armv7"
	}
	ext := ".tar.gz"
	if goos == "windows" {
		ext = ".zip"
	}
	return fmt.Sprintf("crush_%s_%s_%s%s", version, strings.ToUpper(goos[:1])+goos[1:], arch, ext)
}

// checksum finds the SHA-256 of file in a checksums.txt.
func checksum(sums, file string) (string, bool) {
	for line := range strings.Lines(sums) {
		fields := strings.Fields(line)
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == file {
			return fields[0], true
		}
	}
	return "", false
}

// download writes the body at url to w, reporting the fraction done when
// the size is known.
func download(ctx context.Context, url string, w io.Writer, progress func(float64)) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("downloading %s: %s", path.Base(url), resp.Status)
	}
	var r io.Reader = resp.Body
	if progress != nil && resp.ContentLength > 0 {
		r = &progressReader{r: resp.Body, total: resp.ContentLength, progress: progress}
	}
	_, err = io.Copy(w, r)
	return err
}

type progressReader struct {
	r        io.Reader
	read     int64
	total    int64
	progress func(float64)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.read += int64(n)
	p.progress(min(1, float64(p.read)/float64(p.total)))
	return n, err
}

// extract copies the crush binary out of a release archive into a new
// executable file in dir, or the temporary directory when dir is empty,
// and returns its path.
// unpackedPattern names the binary an update unpacks before moving it into
// place.
const unpackedPattern = ".crush-update-*"

func extract(archive string, isZip bool, dir string) (string, error) {
	out, err := os.CreateTemp(dir, unpackedPattern)
	if err != nil {
		return "", err
	}
	defer out.Close()
	found, err := extractTo(out, archive, isZip)
	if err == nil && !found {
		err = errors.New("the release archive has no crush binary")
	}
	if err == nil {
		err = out.Close()
	}
	if err == nil {
		err = os.Chmod(out.Name(), 0o755)
	}
	if err != nil {
		// Windows cannot remove a file that is still open.
		_ = out.Close()
		_ = os.Remove(out.Name())
		return "", err
	}
	return out.Name(), nil
}

func extractTo(w io.Writer, archive string, isZip bool) (bool, error) {
	if isZip {
		r, err := zip.OpenReader(archive)
		if err != nil {
			return false, err
		}
		defer r.Close()
		for _, f := range r.File {
			if path.Base(f.Name) != "crush.exe" || f.FileInfo().IsDir() {
				continue
			}
			rc, err := f.Open()
			if err != nil {
				return false, err
			}
			defer rc.Close()
			_, err = io.Copy(w, rc)
			return true, err
		}
		return false, nil
	}

	f, err := os.Open(archive)
	if err != nil {
		return false, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return false, err
	}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if hdr.Typeflag == tar.TypeReg && path.Base(hdr.Name) == "crush" {
			_, err = io.Copy(w, tr)
			return true, err
		}
	}
}

// replace moves the new binary over the executable.
func replace(bin, exe string) error {
	if runtime.GOOS != "windows" {
		return os.Rename(bin, exe)
	}
	return replaceRunning(bin, exe)
}

// replaceRunning replaces an executable the way Windows needs: it cannot
// overwrite a running executable, but it can move it out of the way. Each
// update moves it to a name of its own, since the one an earlier update
// moved can still run, as the Crush that restarted into that update does
// until the new one exits, and a running executable can be neither
// removed nor replaced.
func replaceRunning(bin, exe string) error {
	dir, base := filepath.Split(exe)
	// Clear what earlier updates moved aside, but for what still runs.
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), base+".old-") {
				_ = os.Remove(filepath.Join(dir, e.Name()))
			}
		}
	}
	aside, err := os.CreateTemp(dir, base+".old-*")
	if err != nil {
		return err
	}
	old := aside.Name()
	_ = aside.Close()
	if err := os.Rename(exe, old); err != nil {
		_ = os.Remove(old)
		return err
	}
	if err := os.Rename(bin, exe); err != nil {
		_ = os.Rename(old, exe)
		return err
	}
	return nil
}

// SudoReady reports whether sudo can run without asking for a password,
// because it needs none or remembers a recent one.
func SudoReady(ctx context.Context) bool {
	return exec.CommandContext(ctx, "sudo", "-n", "true").Run() == nil
}

// SudoLogin is the command that asks for the user's password in the
// terminal, so the update can then run with sudo without asking.
func SudoLogin(ctx context.Context) *exec.Cmd {
	return exec.CommandContext(ctx, "sh", "-c", `printf '\n%s\n\n' "$1"; exec sudo -v`, "sh",
		"Crush needs administrator rights to install the update.")
}

// Launcher returns the Crush the user started. A bare name is looked up
// on PATH again, so after a package manager update it finds the new
// version rather than the file the running process came from.
func Launcher() string {
	arg0 := os.Args[0]
	switch {
	case filepath.Base(arg0) == arg0:
		if p, err := exec.LookPath(arg0); err == nil {
			return p
		}
	case filepath.IsAbs(arg0):
		return arg0
	}
	exe, _ := os.Executable()
	return exe
}

// InstalledVersion runs the Crush at path and returns the version it
// reports, without a leading "v".
func InstalledVersion(ctx context.Context, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "--version").Output()
	if err != nil {
		return "", fmt.Errorf("checking the installed version: %w", err)
	}
	// It prints "crush version v0.105.0".
	fields := strings.Fields(string(out))
	if len(fields) == 0 {
		return "", errors.New("checking the installed version: crush printed nothing")
	}
	return strings.TrimPrefix(fields[len(fields)-1], "v"), nil
}

// Newer reports whether stable version a is newer than stable version b.
func Newer(a, b string) bool {
	pa, pb := strings.Split(strings.TrimPrefix(a, "v"), "."), strings.Split(strings.TrimPrefix(b, "v"), ".")
	for i := range max(len(pa), len(pb)) {
		var na, nb int
		if i < len(pa) {
			na, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			nb, _ = strconv.Atoi(pb[i])
		}
		if na != nb {
			return na > nb
		}
	}
	return false
}
