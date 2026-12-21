package tools

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"io/fs"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/template"
	"unicode/utf8"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/filepathext"
	"github.com/charmbracelet/crush/internal/filetracker"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/redact"
	"github.com/charmbracelet/crush/internal/skills"
	_ "golang.org/x/image/webp"
)

// maxImagePixels caps the decoded size of images accepted by the view tool.
const maxImagePixels int64 = 50_000_000

//go:embed view.md.tpl
var viewDescriptionTmpl []byte

var viewDescriptionTpl = template.Must(
	template.New("viewDescription").
		Parse(string(viewDescriptionTmpl)),
)

type viewDescriptionData struct {
	DefaultReadLimit int
	MaxViewSizeKB    int
}

func viewDescription(readLimit int) string {
	return renderTemplate(viewDescriptionTpl, viewDescriptionData{
		DefaultReadLimit: readLimit,
		MaxViewSizeKB:    MaxViewSize / 1024,
	})
}

type ViewParams struct {
	FilePath string `json:"file_path"`
	Offset   int    `json:"offset,omitempty" description:"0-based start line"`
	Limit    int    `json:"limit,omitempty"`
}

type ViewPermissionsParams struct {
	FilePath string `json:"file_path"`
	Offset   int    `json:"offset"`
	Limit    int    `json:"limit"`
}

type ViewResourceType string

const (
	ViewResourceUnset ViewResourceType = ""
	ViewResourceSkill ViewResourceType = "skill"
)

type ViewResponseMetadata struct {
	FilePath            string           `json:"file_path"`
	ResourceType        ViewResourceType `json:"resource_type,omitempty"`
	ResourceName        string           `json:"resource_name,omitempty"`
	ResourceDescription string           `json:"resource_description,omitempty"`
	// Content is set only in sessions saved before the file text was kept
	// once, in the result content; use ViewFileContent to read it.
	Content string `json:"content,omitempty"`
}

const (
	ViewToolName     = "view"
	MaxViewSize      = 200 * 1024 // 200KB
	DefaultReadLimit = 200
	MaxLineLength    = 2000
)

type contentTooLargeError struct {
	Size int
	Max  int
}

func (e contentTooLargeError) Error() string {
	return fmt.Sprintf("content section is too large (%d bytes). Maximum size is %d bytes", e.Size, e.Max)
}

// NewViewTool returns the view tool. readLimit is how many lines a read
// without a limit returns; zero means DefaultReadLimit.
func NewViewTool(
	lspManager *lsp.Manager,
	permissions permission.Service,
	filetracker filetracker.Service,
	skillTracker *skills.Tracker,
	workingDir string,
	readLimit int,
	skillsRoots ...string,
) fantasy.AgentTool {
	root := fsext.NewRoot(workingDir)
	readLimit = cmp.Or(readLimit, DefaultReadLimit)
	return fantasy.NewAgentTool(
		ViewToolName,
		viewDescription(readLimit),
		func(ctx context.Context, params ViewParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			if params.FilePath == "" {
				return fantasy.NewTextErrorResponse("file_path is required"), nil
			}

			// Handle builtin skill files (crush: prefix).
			if strings.HasPrefix(params.FilePath, skills.BuiltinPrefix) {
				resp, err := readBuiltinFile(params, skillTracker)
				return resp, err
			}

			// Handle relative paths
			filePath := filepathext.SmartJoin(workingDir, params.FilePath)

			sessionID := GetSessionFromContext(ctx)
			if sessionID == "" {
				return fantasy.ToolResponse{}, fmt.Errorf("session ID is required for accessing files outside working directory")
			}

			// Skill files are read without asking; anything else outside the working directory asks.
			realPath, inside := root.Resolve(filePath)
			isSkillFile := isInSkillsPath(realPath, skillsRoots)
			if !inside && !isSkillFile {
				granted, err := askOutside(ctx, permissions, permission.CreatePermissionRequest{
					// Key on the stable parent directory, as the service would
					// for an existing file, and narrow the grant to the file.
					Path:        filepath.Dir(realPath),
					GrantKey:    realPath,
					ToolCallID:  call.ID,
					ToolName:    ViewToolName,
					Action:      "read",
					Description: "Read file outside working directory: " + realPath,
					// The dialog shows FilePath, so name the file actually read, not a link to it.
					Params: ViewPermissionsParams{
						FilePath: realPath,
						Offset:   params.Offset,
						Limit:    params.Limit,
					},
				})
				if err != nil {
					return fantasy.ToolResponse{}, err
				}
				if !granted {
					return PermissionDeniedResponse(permissions, call.ID), nil
				}
			}

			// Check if file exists
			fileInfo, err := os.Stat(realPath)
			if err != nil {
				if os.IsNotExist(err) {
					// Try to offer suggestions for similarly named files
					dir := filepath.Dir(filePath)
					base := filepath.Base(filePath)

					dirEntries, dirErr := os.ReadDir(dir)
					if dirErr == nil {
						var suggestions []string
						for _, entry := range dirEntries {
							if strings.Contains(strings.ToLower(entry.Name()), strings.ToLower(base)) ||
								strings.Contains(strings.ToLower(base), strings.ToLower(entry.Name())) {
								suggestions = append(suggestions, filepath.Join(dir, entry.Name()))
								if len(suggestions) >= 3 {
									break
								}
							}
						}

						if len(suggestions) > 0 {
							return fantasy.NewTextErrorResponse(fmt.Sprintf("File not found: %s\n\nDid you mean one of these?\n%s",
								filePath, strings.Join(suggestions, "\n"))), nil
						}
					}

					return fantasy.NewTextErrorResponse(fmt.Sprintf("File not found: %s", filePath)), nil
				}
				return fantasy.NewTextErrorResponse(fmt.Sprintf("Failed to access file: %s", err)), nil
			}

			// Check if it's a directory
			if fileInfo.IsDir() {
				return fantasy.NewTextErrorResponse(fmt.Sprintf("Path is a directory, not a file: %s", filePath)), nil
			}

			// Set default limit if not provided (no limit for SKILL.md files)
			if params.Limit <= 0 {
				if isSkillFile {
					params.Limit = 1000000 // Effectively no limit for skill files
				} else {
					params.Limit = readLimit
				}
			}

			isSupportedImage, mimeType := getImageMimeType(filePath)
			if isSupportedImage {
				if fileInfo.Size() > MaxViewSize {
					return fantasy.NewTextErrorResponse(fmt.Sprintf("Image file is too large (%d bytes). Maximum size is %d bytes",
						fileInfo.Size(), MaxViewSize)), nil
				}
				if !GetSupportsImagesFromContext(ctx) {
					return UnsupportedMediaResponse(GetModelNameFromContext(ctx)), nil
				}

				imageData, readErr := os.ReadFile(realPath)
				if readErr != nil {
					return fantasy.NewTextErrorResponse(fmt.Sprintf("Failed to read image file: %s", readErr)), nil
				}

				// Some tools save files with a mismatched extension
				// (e.g. pinchtab writes JPEG bytes to a .png file).
				// Providers like Anthropic strictly validate the
				// media type against the base64 magic bytes and 400
				// on mismatch, so prefer the sniffed type whenever
				// it identifies a supported image format.
				mimeType = sniffImageMimeType(imageData, mimeType)

				// A corrupt image that reaches the history is rejected by
				// the provider on every later request, so refuse it here.
				cfg, _, cfgErr := image.DecodeConfig(bytes.NewReader(imageData))
				if cfgErr != nil {
					return fantasy.NewTextErrorResponse(fmt.Sprintf("Image file is corrupt or not a valid image: %s", cfgErr)), nil
				}
				// A tiny file can claim huge dimensions, so check them
				// before a full decode allocates the pixel buffer.
				if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > maxImagePixels {
					return fantasy.NewTextErrorResponse(fmt.Sprintf("Image dimensions %dx%d are invalid or too large. Maximum is %d pixels",
						cfg.Width, cfg.Height, maxImagePixels)), nil
				}
				if _, _, decodeErr := image.Decode(bytes.NewReader(imageData)); decodeErr != nil {
					return fantasy.NewTextErrorResponse(fmt.Sprintf("Image file is corrupt or not a valid image: %s", decodeErr)), nil
				}

				return fantasy.NewImageResponse(imageData, mimeType), nil
			}

			// Read the file content
			maxContentSize := MaxViewSize
			if isSkillFile {
				maxContentSize = 0
			}
			// An editor knows its buffers by the path it opened, not by
			// where links lead.
			readPath := realPath
			if hostFor(ctx, HostRead) != nil {
				readPath = filePath
			}
			content, hasMore, err := readTextFile(ctx, readPath, params.Offset, params.Limit, maxContentSize)
			if err != nil {
				var tooLarge contentTooLargeError
				if errors.As(err, &tooLarge) {
					return fantasy.NewTextErrorResponse(fmt.Sprintf("Content section is too large (%d bytes). Maximum size is %d bytes",
						tooLarge.Size, tooLarge.Max)), nil
				}
				return fantasy.NewTextErrorResponse(fmt.Sprintf("Failed to read file: %s", err)), nil
			}
			if !utf8.ValidString(content) {
				return fantasy.NewTextErrorResponse("File content is not valid UTF-8"), nil
			}

			// Nothing changed, so open the file for later calls without waiting.
			lspManager.OpenInBackground(filePath)
			output := viewOutput(content, params.Offset+1, hasMore)
			output += getDiagnostics(filePath, lspManager)
			filetracker.RecordRead(ctx, sessionID, filePath)

			meta := ViewResponseMetadata{FilePath: filePath}
			if isSkillFile {
				if skill, err := skills.Parse(realPath); err == nil {
					meta.ResourceType = ViewResourceSkill
					meta.ResourceName = skill.Name
					meta.ResourceDescription = skill.Description
					skillTracker.MarkLoaded(skill.Name)
				}
			}

			return fantasy.WithResponseMetadata(
				fantasy.NewTextResponse(output),
				meta,
			), nil
		},
	)
}

// viewOutput wraps the numbered lines of content, which starts at line
// startLine, in the <file> tags ViewFileContent reads back.
func viewOutput(content string, startLine int, hasMore bool) string {
	output := "<file>\n" + addLineNumbers(content, startLine)
	if hasMore {
		output += fmt.Sprintf("\n\n(File has more lines. Use 'offset' parameter to read beyond line %d)",
			startLine+strings.Count(content, "\n"))
	}
	return output + "\n</file>\n"
}

// ViewFileContent returns the file text a view result shows the user, and
// whether it found any: older sessions kept a copy in the metadata, newer
// ones only the numbered lines viewOutput writes. Otherwise it returns
// content as it is.
func ViewFileContent(content string, meta ViewResponseMetadata) (string, bool) {
	if meta.Content != "" {
		return meta.Content, true
	}
	body, ok := strings.CutPrefix(redact.StripNote(content), "<file>\n")
	if !ok {
		return content, false
	}
	var lines []string
	for line := range strings.SplitSeq(body, "\n") {
		num, text, ok := strings.Cut(line, "|")
		if !ok || strings.TrimLeft(num, " ") == "" || strings.Trim(num, " 0123456789") != "" {
			break
		}
		lines = append(lines, text)
	}
	// An empty file has no numbered lines; sessions with a metadata copy
	// showed the content as it is.
	if len(lines) == 0 {
		return content, false
	}
	return strings.Join(lines, "\n"), true
}

func addLineNumbers(content string, startLine int) string {
	if content == "" {
		return ""
	}

	lines := strings.Count(content, "\n") + 1
	// Numbers pad to six columns and are followed by a bar.
	width := max(len(strconv.Itoa(startLine+lines-1)), 6) + 1
	var b strings.Builder
	b.Grow(len(content) + lines*width)
	var num []byte
	for i := 0; ; i++ {
		line, rest, more := strings.Cut(content, "\n")
		num = strconv.AppendInt(num[:0], int64(startLine+i), 10)
		for range 6 - len(num) {
			b.WriteByte(' ')
		}
		b.Write(num)
		b.WriteByte('|')
		b.WriteString(strings.TrimSuffix(line, "\r"))
		if !more {
			break
		}
		b.WriteByte('\n')
		content = rest
	}
	return b.String()
}

func readTextFile(ctx context.Context, filePath string, offset, limit, maxContentSize int) (string, bool, error) {
	file, closeFile, err := openText(ctx, filePath)
	if err != nil {
		return "", false, err
	}
	defer closeFile()

	reader := bufio.NewReader(file)
	var pos int64
	skipped := 0
	for skipped < offset {
		frag, err := reader.ReadSlice('\n')
		pos += int64(len(frag))
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			if err == io.EOF {
				return "", false, nil
			}
			return "", false, err
		}
		skipped++
	}

	lines := make([]string, 0, min(limit, DefaultReadLimit))
	contentSize := 0

	end := redact.WindowEndSize(MaxLineLength)
	var buf []byte
	for len(lines) < limit {
		start := pos
		var n int
		var cut bool
		buf, n, cut, err = readLineEnds(reader, buf[:0], end)
		pos += int64(n)
		if err != nil && err != io.EOF {
			return "", false, err
		}
		lineText, showErr := shownLine(ctx, string(buf), cut, func() (string, error) {
			return readLineAt(file, start)
		})
		if showErr != nil {
			return "", false, showErr
		}
		projectedSize := contentSize + len(lineText)
		if len(lines) > 0 {
			projectedSize++
		}
		if maxContentSize > 0 && projectedSize > maxContentSize {
			return "", false, contentTooLargeError{Size: projectedSize, Max: maxContentSize}
		}
		contentSize = projectedSize
		lines = append(lines, lineText)
		if err == io.EOF {
			break
		}
	}

	// Peek one more line only when we filled the limit.
	hasMore := false
	if len(lines) == limit {
		_, peekErr := reader.Peek(1)
		hasMore = peekErr == nil
	}

	return strings.Join(lines, "\n"), hasMore, nil
}

// readLineEnds reads the next line of r into buf, without its line break,
// and returns how many bytes of r it took. Of a line longer than 2*end
// bytes it keeps only the first and last end, and reports it cut.
func readLineEnds(r *bufio.Reader, buf []byte, end int) ([]byte, int, bool, error) {
	n := 0
	for {
		frag, err := r.ReadSlice('\n')
		n += len(frag)
		buf = append(buf, frag...)
		// Drop the middle once it is longer than an end, but keep the two
		// bytes past the last end that may be a \r\n to trim.
		if len(buf) > 3*end+2 {
			buf = append(buf[:end], buf[len(buf)-end-2:]...)
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		dropped := n - len(buf)
		buf = bytes.TrimSuffix(buf, []byte("\n"))
		buf = bytes.TrimSuffix(buf, []byte("\r"))
		if dropped+len(buf) <= 2*end {
			return buf, n, false, err
		}
		return append(buf[:end], buf[len(buf)-end:]...), n, true, err
	}
}

// shownLine is what view shows of a line readLineEnds returned: for a cut
// line its redacted head, or else the whole line, which whole rereads.
func shownLine(ctx context.Context, line string, cut bool, whole func() (string, error)) (string, error) {
	if cut {
		end := redact.WindowEndSize(MaxLineLength)
		if h, _, ok := redact.WindowEnds(ctx, line[:end], line[end:], MaxLineLength); ok {
			return strings.ToValidUTF8(h[:MaxLineLength], "") + "...", nil
		}
		var err error
		if line, err = whole(); err != nil {
			return "", err
		}
	}
	// Hide secrets before the cut can leave a piece of one too short to
	// recognize.
	if len(line) > MaxLineLength {
		line = redact.Window(ctx, line, MaxLineLength)
	}
	if len(line) > MaxLineLength {
		line = strings.ToValidUTF8(line[:MaxLineLength], "") + "..."
	}
	return line, nil
}

// readLineAt reads the whole line at off in f, without its line break.
func readLineAt(f io.ReaderAt, off int64) (string, error) {
	r := bufio.NewReader(io.NewSectionReader(f, off, math.MaxInt64-off))
	line, err := readLine(r, nil)
	if err != nil && err != io.EOF {
		return "", err
	}
	return string(line), nil
}

func getImageMimeType(filePath string) (bool, string) {
	ext := strings.ToLower(filepath.Ext(filePath))
	switch ext {
	case ".jpg", ".jpeg":
		return true, "image/jpeg"
	case ".png":
		return true, "image/png"
	case ".gif":
		return true, "image/gif"
	case ".webp":
		return true, "image/webp"
	default:
		return false, ""
	}
}

// sniffImageMimeType returns the content-sniffed MIME type when it identifies
// a supported image format. Otherwise it returns the provided fallback, which
// is usually the extension-derived type. Providers that validate the image
// media type against the base64 magic bytes (e.g. Anthropic) reject mismatched
// requests with a 400, so trusting the filename alone is unsafe.
func sniffImageMimeType(data []byte, fallback string) string {
	sniffed := http.DetectContentType(data)
	// http.DetectContentType may return the MIME with a ";" parameter
	// (e.g. "image/svg+xml; charset=utf-8") although current image sniffers
	// return bare types; strip defensively.
	if i := strings.IndexByte(sniffed, ';'); i >= 0 {
		sniffed = strings.TrimSpace(sniffed[:i])
	}
	switch sniffed {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
		return sniffed
	}
	return fallback
}

// isInSkillsPath reports whether the physical filePath is inside one of the physical skillsRoots pinned at load.
func isInSkillsPath(filePath string, skillsRoots []string) bool {
	for _, root := range skillsRoots {
		if fsext.HasPrefix(filePath, root) {
			return true
		}
	}
	return false
}

// readBuiltinFile reads a file from the embedded builtin skills filesystem.
func readBuiltinFile(params ViewParams, skillTracker *skills.Tracker) (fantasy.ToolResponse, error) {
	embeddedPath := "builtin/" + strings.TrimPrefix(params.FilePath, skills.BuiltinPrefix)
	builtinFS := skills.BuiltinFS()

	data, err := fs.ReadFile(builtinFS, embeddedPath)
	if err != nil {
		return fantasy.NewTextErrorResponse(fmt.Sprintf("Builtin file not found: %s", params.FilePath)), nil
	}

	content := string(data)
	if !utf8.ValidString(content) {
		return fantasy.NewTextErrorResponse("File content is not valid UTF-8"), nil
	}

	limit := params.Limit
	if limit <= 0 {
		limit = 1000000 // Effectively no limit for skill files.
	}

	lines := strings.Split(content, "\n")
	offset := min(params.Offset, len(lines))
	lines = lines[offset:]

	hasMore := len(lines) > limit
	if hasMore {
		lines = lines[:limit]
	}

	output := viewOutput(strings.Join(lines, "\n"), offset+1, hasMore)

	meta := ViewResponseMetadata{FilePath: params.FilePath}
	if skill, err := skills.ParseContent(data); err == nil {
		meta.ResourceType = ViewResourceSkill
		meta.ResourceName = skill.Name
		meta.ResourceDescription = skill.Description
		skillTracker.MarkLoaded(skill.Name)
	}

	return fantasy.WithResponseMetadata(
		fantasy.NewTextResponse(output),
		meta,
	), nil
}
