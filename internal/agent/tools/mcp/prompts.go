package mcp

import (
	"context"
	"iter"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type Prompt = mcp.Prompt

// Prompts returns all available MCP prompts.
func (mgr *Manager) Prompts() iter.Seq2[string, []*Prompt] {
	return mgr.prompts.Seq2()
}

// GetPromptMessages retrieves the content of an MCP prompt with the given arguments.
func (mgr *Manager) GetPromptMessages(ctx context.Context, clientName, promptName string, args map[string]string) ([]string, error) {
	var result *mcp.GetPromptResult
	if err := mgr.call(ctx, clientName, promptName, func(c *ClientSession) (err error) {
		result, err = c.GetPrompt(ctx, &mcp.GetPromptParams{
			Name:      promptName,
			Arguments: args,
		})
		return err
	}); err != nil {
		return nil, err
	}

	var messages []string
	for _, msg := range result.Messages {
		if msg.Role == "user" {
			messages = append(messages, blockText(msg.Content))
		}
	}
	return messages, nil
}

// RefreshPrompts gets the updated list of prompts from the MCP and updates the
// Manager's registry.
func (mgr *Manager) RefreshPrompts(ctx context.Context, name string) error {
	return mgr.refresh(ctx, name, "prompts", func(c *Counts) *int { return &c.Prompts }, func(ctx context.Context, session *ClientSession) (int, error) {
		prompts, err := getPrompts(ctx, session)
		if err != nil {
			return 0, err
		}
		return mgr.updatePrompts(name, prompts), nil
	})
}

func getPrompts(ctx context.Context, c *ClientSession) ([]*Prompt, error) {
	if c.InitializeResult().Capabilities.Prompts == nil {
		return nil, nil
	}
	return listAll(func(cursor string) ([]*Prompt, string, error) {
		result, err := c.ListPrompts(ctx, &mcp.ListPromptsParams{Cursor: cursor})
		if err != nil {
			return nil, "", err
		}
		return result.Prompts, result.NextCursor, nil
	}, func(p *Prompt) string { return p.Name })
}

// updatePrompts records a server's prompts and returns how many there are.
func (mgr *Manager) updatePrompts(mcpName string, prompts []*Prompt) int {
	if len(prompts) == 0 {
		mgr.prompts.Del(mcpName)
		return 0
	}
	mgr.prompts.Set(mcpName, prompts)
	return len(prompts)
}
