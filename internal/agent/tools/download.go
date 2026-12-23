package tools

import (
	"cmp"
	"context"
	_ "embed"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/filepathext"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/permission"
)

type DownloadParams struct {
	URL      string `json:"url" description:"The URL to download from"`
	FilePath string `json:"file_path" description:"The local file path where the downloaded content should be saved"`
	Timeout  int    `json:"timeout,omitempty" description:"Optional timeout in seconds (max 600)"`
}

type DownloadPermissionsParams struct {
	URL      string `json:"url"`
	FilePath string `json:"file_path"`
	Timeout  int    `json:"timeout,omitempty"`
}

// DownloadToolName names the retired download tool, whose job fetch's
// file_path now does. Its permission prompts and old transcripts keep the
// name, so grants made for it still apply.
const DownloadToolName = "download"

// maxDownloadTimeout caps a save's timeout in seconds.
const maxDownloadTimeout = 600

// saveURL streams url into filePath after asking permission to write it.
func saveURL(ctx context.Context, callID string, client *http.Client, permissions permission.Service, root fsext.Root, workingDir, url, filePath string, timeout int) (fantasy.ToolResponse, error) {
	filePath = filepathext.SmartJoin(workingDir, filePath)
	// Symlinks are resolved, so a link inside the working directory
	// that points outside is shown, keyed and written as its target.
	realPath, shown := resolveTarget(root, filePath)
	relPath := shown
	if shown == filePath {
		rel, _ := filepath.Rel(workingDir, filePath)
		relPath = cmp.Or(rel, filePath)
	}
	relPath = filepath.ToSlash(relPath)

	sessionID := GetSessionFromContext(ctx)
	if sessionID == "" {
		return fantasy.ToolResponse{}, fmt.Errorf("session ID is required for downloading files")
	}

	p, err := permissions.Request(
		ctx,
		permission.CreatePermissionRequest{
			SessionID: sessionID,
			// The service turns an existing file's Path into its
			// directory, which would change the key once the first
			// download creates the file. Key on the directory, which
			// is stable, and narrow the grant to the file itself.
			Path:        filepath.Dir(realPath),
			GrantKey:    realPath,
			ToolCallID:  callID,
			ToolName:    DownloadToolName,
			Action:      "download",
			Description: fmt.Sprintf("Download file from URL: %s to %s", url, shown),
			Params: DownloadPermissionsParams{
				URL:      url,
				FilePath: shown,
				Timeout:  timeout,
			},
		},
	)
	if err != nil {
		return fantasy.ToolResponse{}, err
	}
	if !p {
		return PermissionDeniedResponse(permissions, callID), nil
	}

	// Handle timeout with context
	requestCtx := ctx
	if timeout > 0 {
		maxTimeout := 600 // 10 minutes
		if timeout > maxTimeout {
			timeout = maxTimeout
		}
		var cancel context.CancelFunc
		requestCtx, cancel = context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
		defer cancel()
	}

	req, err := http.NewRequestWithContext(requestCtx, "GET", url, nil)
	if err != nil {
		return fantasy.NewTextErrorResponse("Failed to create request: " + err.Error()), nil
	}

	req.Header.Set("User-Agent", "crush/1.0")

	resp, err := client.Do(req)
	if err != nil {
		return fantasy.NewTextErrorResponse("Failed to download from URL: " + err.Error()), nil
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fantasy.NewTextErrorResponse(fmt.Sprintf(
			"Request failed with status code: %d %s",
			resp.StatusCode,
			http.StatusText(resp.StatusCode),
		)), nil
	}

	// Write to the path that was resolved and approved, refusing any
	// symlink that appeared along it since, such as one swapped in
	// while the request was in flight.
	outFile, err := fsext.CreateNoFollow(realPath, 0o666)
	if err != nil {
		return fantasy.NewTextErrorResponse("Failed to create output file: " + err.Error()), nil
	}
	defer outFile.Close()

	// Copy data without an explicit size limit.
	// The overall download is still constrained by the HTTP client's timeout
	// and any upstream server limits.
	bytesWritten, err := io.Copy(outFile, resp.Body)
	if err != nil {
		return fantasy.NewTextErrorResponse("Failed to write file: " + err.Error()), nil
	}

	contentType := resp.Header.Get("Content-Type")
	responseMsg := fmt.Sprintf("Successfully downloaded %d bytes to %s", bytesWritten, relPath)
	if contentType != "" {
		responseMsg += fmt.Sprintf(" (Content-Type: %s)", contentType)
	}

	return fantasy.NewTextResponse(responseMsg), nil
}
