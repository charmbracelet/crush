package proto

// Golden-fixture export for the Rust supervisor port (Task 3). This
// test marshals one representative value of each wire type the Rust
// `proto.rs` mirrors into supervisor/tests/fixtures/*.golden.json so
// the Rust golden tests can assert byte-level (Value-level) parity
// with Go's encoding/json output. It is env-gated
// (CRUSH_UPDATE_GOLDEN=1) so the normal suite never rewrites
// fixtures; output is deterministic (encoding/json sorts map keys)
// and regeneration rewrites identical bytes.

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"

	"github.com/charmbracelet/crush/internal/config"
)

func writeGolden(t *testing.T, name string, v any) {
	t.Helper()

	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatalf("marshal %s: %v", name, err)
	}
	data = append(data, '\n')

	dir := filepath.Join("..", "..", "supervisor", "tests", "fixtures")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir fixtures: %v", err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	t.Logf("wrote %s", path)
}

func fptr(v float64) *float64 { return &v }

func TestGoldenExport(t *testing.T) {
	if os.Getenv("CRUSH_UPDATE_GOLDEN") == "" {
		t.Skip("set CRUSH_UPDATE_GOLDEN=1 to rewrite golden fixtures")
	}
	t.Parallel()

	writeGolden(t, "version_info.golden.json", VersionInfo{
		Version:   "1.2.3",
		Commit:    "abc1234",
		BuildID:   "build-42",
		GoVersion: "go1.27.4",
		Platform:  "linux/arm64",
	})

	writeGolden(t, "server_control.golden.json", ServerControl{
		Command: ServerControlShutdownIfIdle,
	})

	writeGolden(t, "error.golden.json", Error{
		Message: "something broke",
	})

	writeGolden(t, "current_session.golden.json", CurrentSession{
		SessionID: "sess-1",
	})

	writeGolden(t, "host_context.golden.json", HostContext{
		OpenFiles:  []string{"/tmp/a.go", "/tmp/b.go"},
		ActiveFile: "/tmp/a.go",
		Line:       42,
	})

	writeGolden(t, "session.golden.json", Session{
		ID:               "sess-1",
		ParentSessionID:  "parent-1",
		Title:            "Hello session",
		MessageCount:     3,
		PromptTokens:     100,
		CompletionTokens: 50,
		EstimatedUsage:   true,
		SummaryMessageID: "sum-1",
		Cost:             1.5,
		Channel:          "chan-1",
		Directory:        "/tmp/ws",
		CreatedAt:        1700000000,
		UpdatedAt:        1700000100,
		IsBusy:           true,
		AttachedClients:  2,
	})

	writeGolden(t, "shell_command_request.golden.json", ShellCommandRequest{
		SessionID:      "sess-1",
		Command:        "ls -la",
		TermWidth:      80,
		IsFirstMessage: true,
	})

	writeGolden(t, "shell_command_response.golden.json", ShellCommandResponse{
		Output:   "done",
		ExitCode: 2,
	})

	writeGolden(t, "run_complete.golden.json", RunComplete{
		SessionID: "sess-1",
		RunID:     "run-1",
		MessageID: "msg-1",
		Text:      "Hello",
	})

	writeGolden(t, "run_complete_error.golden.json", RunComplete{
		SessionID: "sess-1",
		MessageID: "msg-2",
		Error:     "boom",
		Cancelled: true,
	})

	writeGolden(t, "message.golden.json", Message{
		ID:                      "msg-1",
		Role:                    Assistant,
		SessionID:               "sess-1",
		Model:                   "gpt-4o",
		ModelName:               "GPT-4o",
		Provider:                "openai",
		PrismModelID:            "prism-1",
		PrismHypercreditSavings: fptr(0.25),
		CreatedAt:               1700000000,
		UpdatedAt:               1700000010,
		IsSummaryMessage:        true,
		Parts: []ContentPart{
			TextContent{Text: "hello", Hidden: true},
			ReasoningContent{
				Thinking:   "hmm",
				Signature:  "sig",
				StartedAt:  1700000000,
				FinishedAt: 1700000005,
			},
			ToolCall{
				ID:          "tc-1",
				Name:        "shell",
				Input:       `{"command":"ls"}`,
				Type:        "function",
				Finished:    true,
				StartedAtMs: 1700000000100,
			},
			ToolResult{
				ToolCallID:   "tc-1",
				Name:         "shell",
				Content:      "out",
				Data:         "data",
				MIMEType:     "text/plain",
				Metadata:     "{}",
				IsError:      false,
				FinishedAtMs: 1700000000200,
			},
			Finish{
				Reason:  FinishReasonEndTurn,
				Time:    1700000010,
				Message: "done",
				Details: "details",
			},
			ImageURLContent{URL: "https://example.com/i.png", Detail: "high"},
			BinaryContent{Path: "/tmp/x.png", MIMEType: "image/png", Data: []byte{1, 2, 3}},
			ShellCommand{Command: "ls", Output: "files", ExitCode: 0},
			SubAgentReport{
				Label:  "task-1",
				Output: "result",
				Failed: true,
				Model:  "openai/gpt-4o",
			},
		},
	})

	// Parts nil marshals as [] via MarshalParts; the Rust side must
	// default parts to [] as well.
	writeGolden(t, "message_no_parts.golden.json", Message{
		ID:        "msg-0",
		Role:      User,
		SessionID: "sess-1",
		Model:     "gpt-4o",
		Provider:  "openai",
	})

	writeGolden(t, "create_message_params.golden.json", CreateMessageParams{
		Role:      User,
		Model:     "gpt-4o",
		ModelName: "GPT-4o",
		Provider:  "openai",
		Parts: []ContentPart{
			TextContent{Text: "hi"},
			ToolCall{ID: "tc-9", Name: "shell", Input: "{}"},
		},
	})

	writeGolden(t, "agent_message.golden.json", AgentMessage{
		HiddenUserMessage: true,
		SessionID:         "sess-1",
		RunID:             "run-1",
		Prompt:            "do it",
		Attachments: []Attachment{
			{
				FilePath: "/tmp/a.txt",
				FileName: "a.txt",
				MimeType: "text/plain",
				Content:  []byte{1, 2, 3},
			},
		},
	})

	writeGolden(t, "agent_event.golden.json", AgentEvent{
		Type: AgentEventTypeRetry,
		Message: Message{
			ID:        "msg-1",
			Role:      Assistant,
			SessionID: "sess-1",
			Parts:     []ContentPart{TextContent{Text: "x"}},
			Model:     "gpt-4o",
			Provider:  "openai",
		},
		Error:        errors.New("boom"),
		RunID:        "run-1",
		ProviderID:   "openai",
		RetryAttempt: 2,
		RetryNext:    1700000000000,
	})

	writeGolden(t, "agent_info.golden.json", AgentInfo{
		IsBusy:  true,
		IsReady: true,
		Model: catwalk.Model{
			ID:               "gpt-4o",
			Type:             catwalk.TypeCompletions,
			Name:             "GPT-4o",
			Pricing:          catwalk.Pricing{Input: 3, Output: 15, CacheCreate: 0.5, CacheHit: 0.25},
			ContextWindow:    128000,
			DefaultMaxTokens: 4096,
			Reasoning: catwalk.Reasoning{
				Thinking:           catwalk.ThinkingToggleable,
				EffortLevels:       []catwalk.EffortLevel{{Value: "low", Display: "Low"}},
				DefaultEffortLevel: "low",
			},
			Capabilities:   catwalk.Capabilities{Vision: true, Audio: false},
			MaxAttachments: 4,
			Options:        catwalk.ModelOptions{Temperature: fptr(0.7), TopP: fptr(0.9)},
		},
		ModelCfg: config.SelectedModel{
			Model:           "gpt-4o",
			Provider:        "openai",
			ReasoningEffort: "low",
			Think:           true,
			MaxTokens:       4096,
			Temperature:     fptr(0.7),
		},
		MainAgent: "coder",
	})

	// Minimal AgentInfo exercises omitzero on Model.Options (absent
	// when zero) and the always-present zero fields of the nested
	// catwalk shapes.
	writeGolden(t, "agent_info_minimal.golden.json", AgentInfo{
		Model: catwalk.Model{ID: "m-1", Name: "M1"},
	})

	writeWorkspaceGolden(t)
}

// writeWorkspaceGolden marshals a Workspace and injects the top-level
// "agents" map the Rust supervisor carries: Go's Workspace has no
// agents field yet (Config.Agents is json:"-" today), so the map is
// assembled in Go from real config.Agent values and spliced into the
// marshaled workspace. The Rust side serializes agents as a normal
// field; the fixture documents the agreed wire shape.
func writeWorkspaceGolden(t *testing.T) {
	t.Helper()

	ws := Workspace{
		ID:             "ws-1",
		Path:           "/tmp/ws",
		PermissionMode: WorkspacePermissionModeYolo,
		Debug:          true,
		DataDir:        "/tmp/ws/.crush",
		Version:        "1.2.3",
		ClientID:       "client-1",
		Config: &config.Config{
			Schema: "https://example.com/schema.json",
			Models: map[config.SelectedModelType]config.SelectedModel{
				"large": {Model: "gpt-4o", Provider: "openai"},
			},
		},
		ShouldOnboard: true,
		Env:           []string{"A=1", "B=2"},
		Channels:      []string{"chan-1"},
		Prompts:       config.PromptPaths{"coder": "/prompts/coder.md"},
		Skills: []SkillState{
			{Name: "skill-a", Path: "/skills/a", State: SkillStateNormal},
		},
	}

	raw, err := json.Marshal(ws)
	if err != nil {
		t.Fatalf("marshal workspace: %v", err)
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatalf("unmarshal workspace: %v", err)
	}

	agents := map[string]config.Agent{
		"coder": {
			ID:           "coder",
			Name:         "Coder",
			Description:  "The coder agent.",
			Model:        config.SelectedModelTypeLarge,
			AllowedTools: []string{"shell", "edit"},
			AllowedMCP:   map[string][]string{"srv-a": {"tool-1"}},
			ContextPaths: []string{"AGENTS.md"},
		},
	}
	agentsRaw, err := json.Marshal(agents)
	if err != nil {
		t.Fatalf("marshal agents: %v", err)
	}
	fields["agents"] = agentsRaw

	writeGolden(t, "workspace.golden.json", fields)
}
