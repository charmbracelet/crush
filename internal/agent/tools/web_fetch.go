package tools

import (
	"context"
	_ "embed"
	"fmt"
	"html/template"
	"net/http"
	"os"
	"strings"
	"time"

	"charm.land/fantasy"
)

//go:embed web_fetch.md.tpl
var webFetchDescriptionTmpl []byte

var webFetchDescriptionTpl = template.Must(
	template.New("webFetchDescription").
		Parse(string(webFetchDescriptionTmpl)),
)

type webFetchDescriptionData struct {
	GhAvailable bool
	// Readers names the tools that can read a saved large page, e.g.
	// "view and grep"; empty means large pages are truncated inline.
	Readers        string
	LargeContentKB int
}

func webFetchDescription(readers []string) string {
	return renderTemplate(webFetchDescriptionTpl, webFetchDescriptionData{
		GhAvailable:    ghAvailable,
		Readers:        strings.Join(readers, " and "),
		LargeContentKB: LargeContentThreshold / 1000,
	})
}

// NewWebFetchTool creates a simple web fetch tool for subagents (no permissions needed).
// readers names the tools the subagent can read a saved page with; without
// any, large pages are truncated inline instead of saved to a file.
func NewWebFetchTool(workingDir string, client *http.Client, readers []string) fantasy.AgentTool {
	if client == nil {
		client = DefaultHTTPClient(30 * time.Second)
	}

	return fantasy.NewParallelAgentTool(
		WebFetchToolName,
		webFetchDescription(readers),
		func(ctx context.Context, params WebFetchParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			if params.URL == "" {
				return fantasy.NewTextErrorResponse("url is required"), nil
			}

			content, err := FetchURLAndConvert(ctx, client, params.URL)
			if err != nil {
				return fantasy.NewTextErrorResponse(fmt.Sprintf("Failed to fetch URL: %s", err)), nil
			}

			var result strings.Builder

			switch {
			case len(content) <= LargeContentThreshold:
				fmt.Fprintf(&result, "Fetched content from %s:\n\n", params.URL)
				result.WriteString(content)
			case len(readers) == 0:
				fmt.Fprintf(&result, "Fetched content from %s:\n\n", params.URL)
				kept := TruncateUTF8(content, LargeContentThreshold)
				result.WriteString(kept)
				fmt.Fprintf(&result, "\n\nThe page was truncated to its first %d of %d bytes.", len(kept), len(content))
			default:
				tempFile, err := os.CreateTemp(workingDir, "page-*.md")
				if err != nil {
					return fantasy.NewTextErrorResponse(fmt.Sprintf("Failed to create temporary file: %s", err)), nil
				}
				tempFilePath := tempFile.Name()

				if _, err := tempFile.WriteString(content); err != nil {
					_ = tempFile.Close() // Best effort close
					return fantasy.NewTextErrorResponse(fmt.Sprintf("Failed to write content to file: %s", err)), nil
				}
				if err := tempFile.Close(); err != nil {
					return fantasy.NewTextErrorResponse(fmt.Sprintf("Failed to close temporary file: %s", err)), nil
				}

				fmt.Fprintf(&result, "Fetched content from %s (large page)\n\n", params.URL)
				fmt.Fprintf(&result, "Content saved to: %s\n\n", tempFilePath)
				noun := "tools"
				if len(readers) == 1 {
					noun = "tool"
				}
				fmt.Fprintf(&result, "Use the %s %s to analyze this file.", strings.Join(readers, " and "), noun)
			}

			return fantasy.NewTextResponse(result.String()), nil
		},
	)
}
