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
	c, err := mgr.getOrRenewClient(ctx, clientName)
	if err != nil {
		return nil, err
	}
	result, err := c.GetPrompt(ctx, &mcp.GetPromptParams{
		Name:      promptName,
		Arguments: args,
	})
	if err != nil {
		return nil, err
	}

	var messages []string
	for _, msg := range result.Messages {
		if msg.Role != "user" {
			continue
		}
		if textContent, ok := msg.Content.(*mcp.TextContent); ok {
			messages = append(messages, textContent.Text)
		}
	}
	return messages, nil
}

// RefreshPrompts gets the updated list of prompts from the MCP and updates the
// Manager's registry.
func (mgr *Manager) RefreshPrompts(ctx context.Context, name string) error {
	return mgr.refresh(name, "prompts", func(c *Counts) *int { return &c.Prompts }, func(session *ClientSession) (int, error) {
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
	result, err := c.ListPrompts(ctx, &mcp.ListPromptsParams{})
	if err != nil {
		return nil, err
	}
	return result.Prompts, nil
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
