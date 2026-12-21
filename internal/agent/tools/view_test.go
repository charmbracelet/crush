package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/filetracker"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/permission/testutil"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/redact"
	"github.com/stretchr/testify/require"
)

func TestReadTextFileBoundaryCases(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "sample.txt")

	var allLines []string
	for i := range 5 {
		allLines = append(allLines, fmt.Sprintf("line %d", i+1))
	}
	require.NoError(t, os.WriteFile(filePath, []byte(strings.Join(allLines, "\n")), 0o644))

	tests := []struct {
		name        string
		offset      int
		limit       int
		wantContent string
		wantHasMore bool
	}{
		{
			name:        "exactly limit lines remaining",
			offset:      0,
			limit:       5,
			wantContent: "line 1\nline 2\nline 3\nline 4\nline 5",
			wantHasMore: false,
		},
		{
			name:        "limit plus one line remaining",
			offset:      0,
			limit:       4,
			wantContent: "line 1\nline 2\nline 3\nline 4",
			wantHasMore: true,
		},
		{
			name:        "offset at last line",
			offset:      4,
			limit:       3,
			wantContent: "line 5",
			wantHasMore: false,
		},
		{
			name:        "offset beyond eof",
			offset:      10,
			limit:       3,
			wantContent: "",
			wantHasMore: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			gotContent, gotHasMore, err := readTextFile(t.Context(), filePath, tt.offset, tt.limit, 0)
			require.NoError(t, err)
			require.Equal(t, tt.wantContent, gotContent)
			require.Equal(t, tt.wantHasMore, gotHasMore)
		})
	}
}

func TestReadTextFileTruncatesLongLines(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "longline.txt")

	longLine := strings.Repeat("a", MaxLineLength+10)
	require.NoError(t, os.WriteFile(filePath, []byte(longLine), 0o644))

	content, hasMore, err := readTextFile(t.Context(), filePath, 0, 1, 0)
	require.NoError(t, err)
	require.False(t, hasMore)
	require.Equal(t, strings.Repeat("a", MaxLineLength)+"...", content)
}

func TestReadTextFileLineExceeding1MB(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "huge_line.txt")

	hugeLine := strings.Repeat("A", 2*1024*1024) // 2MB — exceeds bufio.Scanner max
	require.NoError(t, os.WriteFile(filePath, []byte(hugeLine), 0o644))

	content, hasMore, err := readTextFile(t.Context(), filePath, 0, 1, 0)
	require.NoError(t, err)
	require.False(t, hasMore)
	require.Equal(t, strings.Repeat("A", MaxLineLength)+"...", content)
}

func TestViewToolAllowsSmallSectionsOfLargeFiles(t *testing.T) {
	t.Parallel()

	workingDir := t.TempDir()
	filePath := filepath.Join(workingDir, "large.txt")
	lines := []string{strings.Repeat("a", MaxViewSize+1), "target line", "after target"}
	require.NoError(t, os.WriteFile(filePath, []byte(strings.Join(lines, "\n")), 0o644))

	tool := newViewToolForTest(workingDir)
	ctx := context.WithValue(context.Background(), SessionIDContextKey, "test-session")
	resp := runViewTool(t, tool, ctx, ViewParams{
		FilePath: filePath,
		Offset:   1,
		Limit:    1,
	})

	require.False(t, resp.IsError)
	require.Contains(t, resp.Content, "     2|target line")
	require.NotContains(t, resp.Content, "File is too large")

	var meta ViewResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	require.NotContains(t, resp.Metadata, `"content"`, "the file text is kept once, in the content")
	content, ok := ViewFileContent(resp.Content, meta)
	require.True(t, ok)
	require.Equal(t, "target line", content)
}

func TestViewToolBlocksOversizedReturnedSections(t *testing.T) {
	t.Parallel()

	workingDir := t.TempDir()
	filePath := filepath.Join(workingDir, "large-section.txt")
	lines := make([]string, DefaultReadLimit)
	for i := range lines {
		lines[i] = strings.Repeat("a", MaxLineLength)
	}
	require.NoError(t, os.WriteFile(filePath, []byte(strings.Join(lines, "\n")), 0o644))

	tool := newViewToolForTest(workingDir)
	ctx := context.WithValue(context.Background(), SessionIDContextKey, "test-session")
	resp := runViewTool(t, tool, ctx, ViewParams{
		FilePath: filePath,
	})

	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "Content section is too large")
}

func TestViewToolBlocksOversizedImages(t *testing.T) {
	t.Parallel()

	workingDir := t.TempDir()
	filePath := filepath.Join(workingDir, "large.png")
	require.NoError(t, os.WriteFile(filePath, []byte(strings.Repeat("a", MaxViewSize+1)), 0o644))

	tool := newViewToolForTest(workingDir)
	ctx := context.WithValue(context.Background(), SessionIDContextKey, "test-session")
	ctx = context.WithValue(ctx, SupportsImagesContextKey, true)
	resp := runViewTool(t, tool, ctx, ViewParams{
		FilePath: filePath,
	})

	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "Image file is too large")
}

func TestViewToolImageValidation(t *testing.T) {
	t.Parallel()

	var valid bytes.Buffer
	require.NoError(t, png.Encode(&valid, image.NewRGBA(image.Rect(0, 0, 8, 8))))

	tests := []struct {
		name    string
		data    []byte
		wantErr bool
	}{
		{"valid png", valid.Bytes(), false},
		{"truncated png", valid.Bytes()[:valid.Len()/2], true},
		{"png header only", valid.Bytes()[:8], true},
		{"garbage", []byte(strings.Repeat("a", 64)), true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			workingDir := t.TempDir()
			filePath := filepath.Join(workingDir, "img.png")
			require.NoError(t, os.WriteFile(filePath, tc.data, 0o644))

			tool := newViewToolForTest(workingDir)
			ctx := context.WithValue(context.Background(), SessionIDContextKey, "test-session")
			ctx = context.WithValue(ctx, SupportsImagesContextKey, true)
			resp := runViewTool(t, tool, ctx, ViewParams{FilePath: filePath})

			if tc.wantErr {
				require.Equal(t, "text", resp.Type)
				require.True(t, resp.IsError)
				require.Contains(t, resp.Content, "corrupt")
				return
			}
			require.Equal(t, "image", resp.Type)
			require.False(t, resp.IsError)
		})
	}
}

func TestViewToolRefusesHugeImageDimensions(t *testing.T) {
	t.Parallel()

	workingDir := t.TempDir()
	filePath := filepath.Join(workingDir, "img.png")
	require.NoError(t, os.WriteFile(filePath, pngHeader(100000, 100000), 0o644))

	tool := newViewToolForTest(workingDir)
	ctx := context.WithValue(context.Background(), SessionIDContextKey, "test-session")
	ctx = context.WithValue(ctx, SupportsImagesContextKey, true)
	resp := runViewTool(t, tool, ctx, ViewParams{FilePath: filePath})

	require.Equal(t, "text", resp.Type)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "too large")
}

// pngHeader returns a PNG signature and IHDR chunk claiming the given size.
func pngHeader(width, height uint32) []byte {
	ihdr := make([]byte, 0, 17)
	ihdr = append(ihdr, "IHDR"...)
	ihdr = binary.BigEndian.AppendUint32(ihdr, width)
	ihdr = binary.BigEndian.AppendUint32(ihdr, height)
	ihdr = append(ihdr, 8, 6, 0, 0, 0)

	data := []byte("\x89PNG\r\n\x1a\n")
	data = binary.BigEndian.AppendUint32(data, 13)
	data = append(data, ihdr...)
	return binary.BigEndian.AppendUint32(data, crc32.ChecksumIEEE(ihdr))
}

func TestReadTextFileEnforcesMaxContentSize(t *testing.T) {
	t.Parallel()

	workingDir := t.TempDir()
	filePath := filepath.Join(workingDir, "oversized.txt")
	lines := []string{
		strings.Repeat("a", MaxLineLength),
		strings.Repeat("b", MaxLineLength),
		"target line",
	}
	require.NoError(t, os.WriteFile(filePath, []byte(strings.Join(lines, "\n")), 0o644))

	content, hasMore, err := readTextFile(t.Context(), filePath, 0, len(lines), MaxLineLength)
	require.ErrorAs(t, err, &contentTooLargeError{})
	require.Empty(t, content)
	require.False(t, hasMore)

	content, hasMore, err = readTextFile(t.Context(), filePath, 2, 1, MaxLineLength)
	require.NoError(t, err)
	require.Equal(t, "target line", content)
	require.False(t, hasMore)
}

func TestReadTextFileAllowsExactMaxContentSize(t *testing.T) {
	t.Parallel()

	workingDir := t.TempDir()
	filePath := filepath.Join(workingDir, "exact-size.txt")
	require.NoError(t, os.WriteFile(filePath, []byte("abcd\nefgh"), 0o644))

	content, hasMore, err := readTextFile(t.Context(), filePath, 0, 2, len("abcd\nefgh"))
	require.NoError(t, err)
	require.Equal(t, "abcd\nefgh", content)
	require.False(t, hasMore)
}

type mockViewPermissionService struct {
	*pubsub.Broker[permission.PermissionRequest]
}

func (m *mockViewPermissionService) Request(ctx context.Context, req permission.CreatePermissionRequest) (bool, error) {
	return true, nil
}

func (m *mockViewPermissionService) Grant(req permission.PermissionRequest) bool { return true }

func (m *mockViewPermissionService) Deny(req permission.PermissionRequest) bool { return true }

func (m *mockViewPermissionService) GrantPersistent(req permission.PermissionRequest) bool {
	return true
}

func (m *mockViewPermissionService) AutoApproveSession(sessionID string) {}

func (m *mockViewPermissionService) InheritAutoApproval(parentSessionID, childSessionID string) {}

func (m *mockViewPermissionService) ActiveRequests() []permission.PermissionRequest {
	return nil
}

func (m *mockViewPermissionService) SetSessionScope(scope permission.SessionScope) {}

func (m *mockViewPermissionService) SetSkipRequests(skip bool) {}

func (m *mockViewPermissionService) SkipRequests() bool {
	return false
}

func (m *mockViewPermissionService) SetPermissionMode(mode permission.PermissionMode) {}

func (m *mockViewPermissionService) PermissionMode() permission.PermissionMode {
	return permission.PermissionModeNormal
}

func (m *mockViewPermissionService) SubscribeNotifications(ctx context.Context) <-chan pubsub.Event[permission.PermissionNotification] {
	return make(<-chan pubsub.Event[permission.PermissionNotification])
}

func (m *mockViewPermissionService) SubscribeModeChanges(ctx context.Context) <-chan pubsub.Event[permission.ModeChangedEvent] {
	return make(<-chan pubsub.Event[permission.ModeChangedEvent])
}

type mockFileTracker struct{}

func (m mockFileTracker) RecordRead(ctx context.Context, sessionID, path string) {}

func (m mockFileTracker) LastReadTime(ctx context.Context, sessionID, path string) time.Time {
	return time.Time{}
}

func (m mockFileTracker) ListReadFiles(ctx context.Context, sessionID string) ([]string, error) {
	return nil, nil
}

func newViewToolForTest(workingDir string) fantasy.AgentTool {
	permissions := &testutil.MockPermissionService{Broker: pubsub.NewBroker[permission.PermissionRequest]()}
	return NewViewTool(nil, permissions, mockFileTracker{}, nil, workingDir, 0)
}

func runViewTool(t *testing.T, tool fantasy.AgentTool, ctx context.Context, params ViewParams) fantasy.ToolResponse {
	t.Helper()

	input, err := json.Marshal(params)
	require.NoError(t, err)

	call := fantasy.ToolCall{
		ID:    "test-call",
		Name:  ViewToolName,
		Input: string(input),
	}

	resp, err := tool.Run(ctx, call)
	require.NoError(t, err)
	return resp
}

var _ filetracker.Service = mockFileTracker{}

func TestReadBuiltinFile(t *testing.T) {
	t.Parallel()

	t.Run("reads crush-config skill", func(t *testing.T) {
		t.Parallel()

		resp, err := readBuiltinFile(ViewParams{
			FilePath: "crush://skills/crush-config/SKILL.md",
		}, nil)
		require.NoError(t, err)
		require.NotEmpty(t, resp.Content)
		require.Contains(t, resp.Content, "Crush Configuration")
	})

	t.Run("not found", func(t *testing.T) {
		t.Parallel()

		resp, err := readBuiltinFile(ViewParams{
			FilePath: "crush://skills/nonexistent/SKILL.md",
		}, nil)
		require.NoError(t, err)
		require.True(t, resp.IsError)
	})

	t.Run("metadata has skill info", func(t *testing.T) {
		t.Parallel()

		resp, err := readBuiltinFile(ViewParams{
			FilePath: "crush://skills/crush-config/SKILL.md",
		}, nil)
		require.NoError(t, err)

		var meta ViewResponseMetadata
		require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
		require.Equal(t, ViewResourceSkill, meta.ResourceType)
		require.Equal(t, "crush-config", meta.ResourceName)
		require.NotEmpty(t, meta.ResourceDescription)
	})

	t.Run("respects offset", func(t *testing.T) {
		t.Parallel()

		resp, err := readBuiltinFile(ViewParams{
			FilePath: "crush://skills/crush-config/SKILL.md",
			Offset:   5,
		}, nil)
		require.NoError(t, err)
		require.NotContains(t, resp.Content, "     1|")
	})
}

func TestSniffImageMimeType(t *testing.T) {
	t.Parallel()

	jpegMagic := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F'}
	pngMagic := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}
	gifMagic := []byte("GIF89a")
	// Minimal RIFF/WEBP header.
	webpMagic := append([]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), make([]byte, 16)...)
	random := []byte("not an image at all, just text")

	cases := []struct {
		name     string
		data     []byte
		fallback string
		want     string
	}{
		{"jpeg bytes in .png file uses sniffed", jpegMagic, "image/png", "image/jpeg"},
		{"png bytes in .jpg file uses sniffed", pngMagic, "image/jpeg", "image/png"},
		{"gif bytes uses sniffed", gifMagic, "image/png", "image/gif"},
		{"webp bytes uses sniffed", webpMagic, "image/png", "image/webp"},
		{"matching extension and content keeps sniffed", pngMagic, "image/png", "image/png"},
		{"unsniffable content falls back", random, "image/png", "image/png"},
		{"empty content falls back", nil, "image/jpeg", "image/jpeg"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, sniffImageMimeType(tc.data, tc.fallback))
		})
	}
}

func (m *mockViewPermissionService) SetPermissionHooks(permission.PermissionHooks) {}
func (m *mockViewPermissionService) DenialReason(string) string                    { return "" }
func (m *mockViewPermissionService) EscalationNote(string) string                  { return "" }

func TestReadTextFileHidesSecretWindowHidesWithLineWhole(t *testing.T) {
	t.Parallel()
	password := strings.Repeat("Ab1(cD2)eF", 7000)
	line := strings.Repeat("x", 1970) + `"password":"` + password + `"` + strings.Repeat("w", 150000) +
		`"api_key":"` + strings.Repeat("Zq8wXk2p", 8300) + `"`
	path := filepath.Join(t.TempDir(), "line")
	require.NoError(t, os.WriteFile(path, []byte(line+"\n"), 0o600))
	got, _, err := readTextFile(t.Context(), path, 0, 1, 0)
	require.NoError(t, err)
	require.NotContains(t, got, password[:10])
	if !raceEnabled {
		requireViewsLineAsBefore(t, line)
	}
}

// windowAsBuilt is what readTextFile shows of line, built from what
// readLineEnds keeps of it, and whether it can do so without reading the
// line whole.
func windowAsBuilt(t *testing.T, line string) (string, bool) {
	t.Helper()
	end := redact.WindowEndSize(MaxLineLength)
	buf, _, cut, err := readLineEnds(bufio.NewReader(strings.NewReader(line+"\n")), nil, end)
	require.NoError(t, err)
	if cut {
		require.Equal(t, line[:end], string(buf[:end]))
		require.Equal(t, line[len(line)-end:], string(buf[end:]))
	} else {
		require.Equal(t, line, string(buf))
	}
	reread := false
	got, err := shownLine(t.Context(), string(buf), cut, func() (string, error) {
		reread = true
		return line, nil
	})
	require.NoError(t, err)
	return got, !reread
}

// viewed is what readTextFile keeps of a line Window returned.
func viewed(s string) string {
	if len(s) > MaxLineLength {
		return strings.ToValidUTF8(s[:MaxLineLength], "") + "..."
	}
	return s
}

func TestWindowAsBuiltMatchesWholeLine(t *testing.T) {
	t.Parallel()
	tail := redact.WindowEndSize(MaxLineLength)
	keep := 2 * tail
	// Secrets across the cut at MaxLineLength, across the end of Window's
	// head and the start of its tail, and in its tail.
	sizes, ats, kinds := []int{keep + tail}, []int{MaxLineLength - 20}, byte(1)
	if !testing.Short() && !raceEnabled {
		sizes, ats, kinds = []int{keep + 1, keep + tail, 400_000}, []int{MaxLineLength - 20, tail - 30, -tail - 30}, 4
	}
	used, reread := 0, 0
	for _, n := range sizes {
		for _, at := range ats {
			if at < 0 {
				at += n
			}
			for kind := range kinds {
				for _, tailSecret := range []bool{false, true} {
					line := longLine(n, at, 70_000, kind, tailSecret)
					got, ok := windowAsBuilt(t, line)
					if !ok {
						reread++
						continue
					}
					used++
					require.Equal(t, viewed(redact.Window(t.Context(), line, MaxLineLength)), got,
						"n=%d at=%d kind=%d tail=%v", n, at, kind, tailSecret)
				}
			}
		}
	}
	require.NotZero(t, used)
	require.NotZero(t, reread)
}

func FuzzReadTextFileLongLine(f *testing.F) {
	keep := 2 * redact.WindowEndSize(MaxLineLength)
	f.Add(uint32(11), uint32(MaxLineLength-20), uint32(70_000), byte(0), true)
	f.Add(uint32(keep/2+20), uint32(keep/2-30), uint32(40), byte(1), false)
	f.Add(uint32(10), uint32(1970), uint32(70_000), byte(0), true)
	f.Fuzz(func(t *testing.T, n, at, length uint32, kind byte, tailSecret bool) {
		if raceEnabled {
			t.Skip("too slow under the race detector")
		}
		// Lines from just short of the length readLineEnds cuts to a
		// little over one end past it keep each run cheap.
		size := keep - 10 + int(n%uint32(keep/2+4096))
		line := longLine(size, int(at%uint32(size)), int(length%200_000), kind, tailSecret)
		got, ok := windowAsBuilt(t, line)
		if ok {
			require.Equal(t, viewed(redact.Window(t.Context(), line, MaxLineLength)), got)
		}
		requireViewsLineAsBefore(t, line)
	})
}

func TestReadTextFileMarksCutLineWhoseHeadJustFits(t *testing.T) {
	t.Parallel()
	end := redact.WindowEndSize(MaxLineLength)
	// A password that shrinks the hidden head to exactly MaxLineLength,
	// which still leaves the line longer than that.
	line := func(n int) string {
		password := strings.Repeat("Ab1(cD2)eF", n/10+1)[:n]
		s := strings.Repeat("x", 100) + `"password":"` + password + `"`
		return s + strings.Repeat("y", 3*end-len(s))
	}
	n := end - MaxLineLength
	for range 5 {
		n += len(redact.Hide(t.Context(), line(n)[:end])) - MaxLineLength
	}
	s := line(n)
	require.Len(t, redact.Hide(t.Context(), s[:end]), MaxLineLength)
	got, ok := windowAsBuilt(t, s)
	require.True(t, ok)
	require.True(t, strings.HasSuffix(got, "..."))
	path := filepath.Join(t.TempDir(), "line")
	require.NoError(t, os.WriteFile(path, []byte(s), 0o600))
	got, _, err := readTextFile(t.Context(), path, 0, 1, 0)
	require.NoError(t, err)
	require.Equal(t, viewed(redact.Window(t.Context(), s, MaxLineLength)), got)
}

// TestViewReadsAndDescribesItsLimit verifies the tool reads the limit it was
// built with and states that number once, in its description only.
func TestViewReadsAndDescribesItsLimit(t *testing.T) {
	t.Parallel()

	workingDir := t.TempDir()
	filePath := filepath.Join(workingDir, "long.txt")
	var b strings.Builder
	for i := range 300 {
		fmt.Fprintf(&b, "line %d\n", i+1)
	}
	require.NoError(t, os.WriteFile(filePath, []byte(b.String()), 0o644))

	permissions := &testutil.MockPermissionService{Broker: pubsub.NewBroker[permission.PermissionRequest]()}
	tool := NewViewTool(nil, permissions, mockFileTracker{}, nil, workingDir, 100)
	info := tool.Info()
	require.Contains(t, info.Description, "default 100,")
	schema, err := json.Marshal(info.Parameters)
	require.NoError(t, err)
	require.NotContains(t, string(schema), "Default", "the schema must not state its own default")

	ctx := context.WithValue(context.Background(), SessionIDContextKey, "test-session")
	resp := runViewTool(t, tool, ctx, ViewParams{FilePath: filePath})
	require.Contains(t, resp.Content, "   100|line 100")
	require.NotContains(t, resp.Content, "   101|")

	require.Contains(t, newViewToolForTest(workingDir).Info().Description, fmt.Sprintf("default %d,", DefaultReadLimit))
}
