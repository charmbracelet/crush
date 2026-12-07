//go:build liteprovider

package anthropic

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/fantasy"

	"github.com/charmbracelet/crush/internal/agent/liteprovider/sse"
)

type sseMessage struct {
	ID    string   `json:"id"`
	Usage apiUsage `json:"usage"`
}

type sseDelta struct {
	Type        string `json:"type"`
	Text        string `json:"text"`
	Thinking    string `json:"thinking"`
	Signature   string `json:"signature"`
	PartialJSON string `json:"partial_json"`
	StopReason  string `json:"stop_reason"`
}

type sseError struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

type ssePayload struct {
	Type         string        `json:"type"`
	Index        int           `json:"index"`
	Message      *sseMessage   `json:"message"`
	ContentBlock *contentBlock `json:"content_block"`
	Delta        *sseDelta     `json:"delta"`
	Usage        *apiUsage     `json:"usage"`
	Error        *sseError     `json:"error"`
}

type streamBlock struct {
	kind             string
	id               string
	name             string
	providerExecuted bool
	input            strings.Builder
	startInput       string
	signature        strings.Builder
	redacted         string
}

func (b *streamBlock) arguments() string {
	if b.input.Len() > 0 {
		return b.input.String()
	}
	if b.startInput != "" {
		return b.startInput
	}
	return "{}"
}

func reasoningProviderMetadata(signature, redactedData string) fantasy.ProviderMetadata {
	switch {
	case signature != "":
		return fantasy.ProviderMetadata{
			Name: &ReasoningOptionMetadata{Signature: signature},
		}
	case redactedData != "":
		return fantasy.ProviderMetadata{
			Name: &ReasoningOptionMetadata{RedactedData: redactedData},
		}
	default:
		return nil
	}
}

func streamErrorPart(payload *ssePayload) error {
	errType, message := "", ""
	if payload.Error != nil {
		errType = payload.Error.Type
		message = payload.Error.Message
	}
	title := "provider stream error"
	switch errType {
	case "overloaded_error":
		title = "provider overloaded"
	case "rate_limit_error":
		title = "rate limit exceeded"
	case "":
	default:
		title = strings.ReplaceAll(errType, "_", " ")
	}
	if message == "" {
		message = errType
	}
	return &fantasy.ProviderError{
		Title:          title,
		Message:        message,
		ErrorType:      errType,
		TransientError: fantasy.TransientStreamErrorTypes[errType],
	}
}

// Stream implements fantasy.LanguageModel.
func (a languageModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	params, warnings, err := a.prepareParams(call)
	if err != nil {
		return nil, err
	}

	resp, err := a.send(ctx, call, params, true)
	if err != nil {
		return nil, err
	}

	return func(yield func(fantasy.StreamPart) bool) {
		defer resp.Body.Close()

		var receivedAt time.Time
		emit := func(part fantasy.StreamPart) bool {
			if receivedAt.IsZero() {
				receivedAt = time.Now()
			}
			part.ReceivedAt = receivedAt
			return yield(part)
		}

		if len(warnings) > 0 {
			if !emit(fantasy.StreamPart{
				Type:     fantasy.StreamPartTypeWarnings,
				Warnings: warnings,
			}) {
				return
			}
		}

		var (
			messageID      string
			usage          apiUsage
			stopReason     string
			sawMessageStop bool
		)
		blocks := map[int]*streamBlock{}

		decoder := sse.NewDecoder(resp.Body)
		for {
			event, err := decoder.Next()
			if err != nil {
				if errors.Is(err, io.EOF) {
					break
				}
				emit(fantasy.StreamPart{
					Type:  fantasy.StreamPartTypeError,
					Error: fantasy.WrapTransportError(err),
				})
				return
			}
			if len(event.Data) == 0 {
				continue
			}

			var payload ssePayload
			if err := json.Unmarshal(event.Data, &payload); err != nil {
				continue
			}
			eventType := payload.Type
			if eventType == "" {
				eventType = event.Type
			}

			switch eventType {
			case "message_start":
				if payload.Message != nil {
					messageID = payload.Message.ID
					usage = payload.Message.Usage
				}
				// The SDK treats message_start as an unhandled event and emits
				// a keepalive for it; mirror that for stream parity.
				if !emit(fantasy.StreamPart{Type: fantasy.StreamPartTypeKeepalive}) {
					return
				}

			case "content_block_start":
				if payload.ContentBlock == nil {
					continue
				}
				block := payload.ContentBlock
				current := &streamBlock{
					kind:       block.Type,
					id:         block.ID,
					name:       block.Name,
					redacted:   block.Data,
					startInput: string(block.Input),
				}
				switch block.Type {
				case "text":
					blocks[payload.Index] = current
					if !emit(fantasy.StreamPart{
						Type: fantasy.StreamPartTypeTextStart,
						ID:   strconv.Itoa(payload.Index),
					}) {
						return
					}
				case "thinking":
					blocks[payload.Index] = current
					if !emit(fantasy.StreamPart{
						Type: fantasy.StreamPartTypeReasoningStart,
						ID:   strconv.Itoa(payload.Index),
					}) {
						return
					}
				case "redacted_thinking":
					blocks[payload.Index] = current
					if !emit(fantasy.StreamPart{
						Type:             fantasy.StreamPartTypeReasoningStart,
						ID:               strconv.Itoa(payload.Index),
						ProviderMetadata: reasoningProviderMetadata("", block.Data),
					}) {
						return
					}
				case "tool_use":
					current.providerExecuted = false
					blocks[payload.Index] = current
					if !emit(fantasy.StreamPart{
						Type:          fantasy.StreamPartTypeToolInputStart,
						ID:            block.ID,
						ToolCallName:  block.Name,
						ToolCallInput: "",
					}) {
						return
					}
				case "server_tool_use":
					current.providerExecuted = true
					blocks[payload.Index] = current
					if !emit(fantasy.StreamPart{
						Type:             fantasy.StreamPartTypeToolInputStart,
						ID:               block.ID,
						ToolCallName:     block.Name,
						ToolCallInput:    "",
						ProviderExecuted: true,
					}) {
						return
					}
				}

			case "content_block_delta":
				if payload.Delta == nil {
					continue
				}
				delta := payload.Delta
				switch delta.Type {
				case "text_delta":
					if !emit(fantasy.StreamPart{
						Type:  fantasy.StreamPartTypeTextDelta,
						ID:    strconv.Itoa(payload.Index),
						Delta: delta.Text,
					}) {
						return
					}
				case "thinking_delta":
					if !emit(fantasy.StreamPart{
						Type:  fantasy.StreamPartTypeReasoningDelta,
						ID:    strconv.Itoa(payload.Index),
						Delta: delta.Thinking,
					}) {
						return
					}
				case "signature_delta":
					if block, ok := blocks[payload.Index]; ok {
						block.signature.WriteString(delta.Signature)
					}
					if !emit(fantasy.StreamPart{
						Type: fantasy.StreamPartTypeReasoningDelta,
						ID:   strconv.Itoa(payload.Index),
						ProviderMetadata: fantasy.ProviderMetadata{
							Name: &ReasoningOptionMetadata{Signature: delta.Signature},
						},
					}) {
						return
					}
				case "input_json_delta":
					block, ok := blocks[payload.Index]
					if !ok {
						continue
					}
					block.input.WriteString(delta.PartialJSON)
					if !emit(fantasy.StreamPart{
						Type:          fantasy.StreamPartTypeToolInputDelta,
						ID:            block.id,
						ToolCallInput: delta.PartialJSON,
					}) {
						return
					}
				}

			case "content_block_stop":
				block, ok := blocks[payload.Index]
				if !ok {
					continue
				}
				delete(blocks, payload.Index)
				switch block.kind {
				case "text":
					if !emit(fantasy.StreamPart{
						Type: fantasy.StreamPartTypeTextEnd,
						ID:   strconv.Itoa(payload.Index),
					}) {
						return
					}
				case "thinking":
					if !emit(fantasy.StreamPart{
						Type:             fantasy.StreamPartTypeReasoningEnd,
						ID:               strconv.Itoa(payload.Index),
						ProviderMetadata: reasoningProviderMetadata(block.signature.String(), ""),
					}) {
						return
					}
				case "redacted_thinking":
					if !emit(fantasy.StreamPart{
						Type:             fantasy.StreamPartTypeReasoningEnd,
						ID:               strconv.Itoa(payload.Index),
						ProviderMetadata: reasoningProviderMetadata("", block.redacted),
					}) {
						return
					}
				case "tool_use", "server_tool_use":
					if !closeToolBlock(block, emit) {
						return
					}
				}

			case "message_delta":
				if payload.Delta != nil && payload.Delta.StopReason != "" {
					stopReason = payload.Delta.StopReason
				}
				if payload.Usage != nil {
					usage.OutputTokens = payload.Usage.OutputTokens
				}
				// The SDK treats message_delta as an unhandled event and emits
				// a keepalive for it; mirror that for stream parity.
				if !emit(fantasy.StreamPart{Type: fantasy.StreamPartTypeKeepalive}) {
					return
				}

			case "message_stop":
				sawMessageStop = true

			case "error":
				emit(fantasy.StreamPart{
					Type:  fantasy.StreamPartTypeError,
					Error: streamErrorPart(&payload),
				})
				return

			default:
				if !emit(fantasy.StreamPart{Type: fantasy.StreamPartTypeKeepalive}) {
					return
				}
			}
		}

		if !sawMessageStop || stopReason == "" {
			err := ctx.Err()
			if err == nil {
				err = fantasy.NewIncompleteStreamError()
			}
			emit(fantasy.StreamPart{
				Type:  fantasy.StreamPartTypeError,
				Error: err,
			})
			return
		}

		// A turn stopped at max_tokens may not send content_block_stop for
		// the block it was writing. Emit what is still open so the call is
		// reported as invalid rather than dropped.
		indices := mapKeys(blocks)
		slices.Sort(indices)
		for _, index := range indices {
			if !closeToolBlock(blocks[index], emit) {
				return
			}
		}

		emit(fantasy.StreamPart{
			Type:             fantasy.StreamPartTypeFinish,
			ID:               messageID,
			FinishReason:     mapFinishReason(stopReason),
			Usage:            usage.toFantasy(),
			ProviderMetadata: fantasy.ProviderMetadata{},
		})
	}, nil
}

func closeToolBlock(block *streamBlock, emit func(fantasy.StreamPart) bool) bool {
	if block.kind != "tool_use" && block.kind != "server_tool_use" {
		return true
	}
	if !emit(fantasy.StreamPart{
		Type:             fantasy.StreamPartTypeToolInputEnd,
		ID:               block.id,
		ProviderExecuted: block.providerExecuted,
	}) {
		return false
	}
	return emit(fantasy.StreamPart{
		Type:             fantasy.StreamPartTypeToolCall,
		ID:               block.id,
		ToolCallName:     block.name,
		ToolCallInput:    block.arguments(),
		ProviderExecuted: block.providerExecuted,
	})
}

func mapKeys[K comparable, V any](m map[K]V) []K {
	keys := make([]K, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	return keys
}

var _ fantasy.LanguageModel = languageModel{}
var _ fantasy.Provider = (*provider)(nil)
