package tools

import (
	"context"
	"encoding/json"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/codemode"
)

// ExecuteCatalogExclusions are tools never exposed inside execute code.
//
// "subagent" is a literal because tools must not import internal/agent, which
// would create an import cycle.
var ExecuteCatalogExclusions = []string{ExecuteToolName, "subagent", QuestionToolName}

// BuildExecuteCatalog builds a flat top-level Catalog from the given agent
// tools, skipping any whose name is excluded or whose Run is unusable. When
// exclude is empty, ExecuteCatalogExclusions is used.
func BuildExecuteCatalog(agentTools []fantasy.AgentTool, exclude ...string) codemode.Catalog {
	if len(exclude) == 0 {
		exclude = ExecuteCatalogExclusions
	}
	skip := make(map[string]bool, len(exclude))
	for _, name := range exclude {
		skip[name] = true
	}

	catalog := codemode.Catalog{
		Tools: make([]codemode.Tool, 0, len(agentTools)),
	}
	for _, agentTool := range agentTools {
		if agentTool == nil {
			continue
		}
		info := agentTool.Info()
		if info.Name == "" || skip[info.Name] {
			continue
		}
		tool := agentTool
		name := info.Name
		catalog.Tools = append(catalog.Tools, codemode.Tool{
			Name:        name,
			Description: info.Description,
			Run: func(ctx context.Context, args map[string]any) (codemode.Result, error) {
				return runCatalogTool(ctx, tool, name, args), nil
			},
		})
	}
	return catalog
}

// runCatalogTool forwards one sandbox call to an agent tool and maps the
// fantasy response into a codemode.Result.
func runCatalogTool(ctx context.Context, tool fantasy.AgentTool, name string, args map[string]any) codemode.Result {
	input := "{}"
	if b, err := json.Marshal(args); err == nil {
		input = string(b)
	}

	resp, err := tool.Run(ctx, fantasy.ToolCall{Name: name, Input: input})
	if err != nil {
		return codemode.Result{Output: err.Error(), IsError: true}
	}

	result := codemode.Result{
		Output:  resp.Content,
		IsError: resp.IsError,
	}
	if resp.Metadata != "" {
		var meta map[string]any
		if err := json.Unmarshal([]byte(resp.Metadata), &meta); err == nil {
			result.Metadata = meta
			result.Files = filesFromMetadata(meta)
		}
	}
	return result
}

// filesFromMetadata derives the touched files a tool reported, accepting
// either a "files" array or a single "path"/"filePath" string. Parse errors
// are ignored because this is best-effort.
func filesFromMetadata(meta map[string]any) []string {
	var files []string
	if raw, ok := meta["files"]; ok {
		switch v := raw.(type) {
		case []string:
			files = append(files, v...)
		case []any:
			for _, item := range v {
				if s, ok := item.(string); ok {
					files = append(files, s)
				}
			}
		}
	}
	for _, key := range []string{"path", "filePath"} {
		if s, ok := meta[key].(string); ok && s != "" {
			files = append(files, s)
		}
	}
	return files
}
