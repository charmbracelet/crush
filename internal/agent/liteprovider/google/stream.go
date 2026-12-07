//go:build liteprovider && !nogoogle

package google

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"charm.land/fantasy"

	"github.com/charmbracelet/crush/internal/agent/liteprovider/sse"
)

// Stream implements fantasy.LanguageModel.
func (g *languageModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	req, warnings, err := g.prepareParams(call)
	if err != nil {
		return nil, err
	}
	if len(req.Contents) == 0 {
		return nil, fmt.Errorf("no messages to send")
	}

	resp, err := g.send(ctx, call, req, true)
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
			toolCalls               []fantasy.ToolCallContent
			isActiveText            bool
			isActiveReasoning       bool
			blockCounter            int
			currentTextBlockID      string
			currentReasoningBlockID string
			usage                   *fantasy.Usage
			lastFinishReason        fantasy.FinishReason
		)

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

			var chunk generateContentResponse
			if err := json.Unmarshal(event.Data, &chunk); err != nil {
				continue
			}

			if len(chunk.Candidates) > 0 && chunk.Candidates[0].Content != nil {
				for _, part := range chunk.Candidates[0].Content.Parts {
					switch {
					case part.Text != "":
						delta := part.Text
						if part.Thought {
							if isActiveText {
								isActiveText = false
								if !emit(fantasy.StreamPart{
									Type: fantasy.StreamPartTypeTextEnd,
									ID:   currentTextBlockID,
								}) {
									return
								}
							}

							if !isActiveReasoning {
								isActiveReasoning = true
								currentReasoningBlockID = fmt.Sprintf("%d", blockCounter)
								blockCounter++
								if !emit(fantasy.StreamPart{
									Type: fantasy.StreamPartTypeReasoningStart,
									ID:   currentReasoningBlockID,
								}) {
									return
								}
							}

							if !emit(fantasy.StreamPart{
								Type:  fantasy.StreamPartTypeReasoningDelta,
								ID:    currentReasoningBlockID,
								Delta: delta,
							}) {
								return
							}
							continue
						}

						if !isActiveText {
							isActiveText = true
							currentTextBlockID = fmt.Sprintf("%d", blockCounter)
							blockCounter++
							if !emit(fantasy.StreamPart{
								Type: fantasy.StreamPartTypeTextStart,
								ID:   currentTextBlockID,
							}) {
								return
							}
						}

						if isActiveReasoning {
							isActiveReasoning = false
							metadata := &ReasoningMetadata{
								Signature: decodeThoughtSignature(part.ThoughtSignature),
							}
							if !emit(fantasy.StreamPart{
								Type:             fantasy.StreamPartTypeReasoningEnd,
								ID:               currentReasoningBlockID,
								ProviderMetadata: fantasy.ProviderMetadata{Name: metadata},
							}) {
								return
							}
						} else if part.ThoughtSignature != "" {
							metadata := &ReasoningMetadata{
								Signature: decodeThoughtSignature(part.ThoughtSignature),
							}
							if !emit(fantasy.StreamPart{
								Type: fantasy.StreamPartTypeReasoningStart,
								ID:   currentReasoningBlockID,
							}) {
								return
							}
							if !emit(fantasy.StreamPart{
								Type:             fantasy.StreamPartTypeReasoningEnd,
								ID:               currentReasoningBlockID,
								ProviderMetadata: fantasy.ProviderMetadata{Name: metadata},
							}) {
								return
							}
						}

						if !emit(fantasy.StreamPart{
							Type:  fantasy.StreamPartTypeTextDelta,
							ID:    currentTextBlockID,
							Delta: delta,
						}) {
							return
						}

					case part.FunctionCall != nil:
						if isActiveText {
							isActiveText = false
							if !emit(fantasy.StreamPart{
								Type: fantasy.StreamPartTypeTextEnd,
								ID:   currentTextBlockID,
							}) {
								return
							}
						}

						toolCallID := cmp.Or(part.FunctionCall.ID, g.options.toolCallIDFunc())

						if isActiveReasoning {
							isActiveReasoning = false
							metadata := &ReasoningMetadata{
								Signature: decodeThoughtSignature(part.ThoughtSignature),
								ToolID:    toolCallID,
							}
							if !emit(fantasy.StreamPart{
								Type:             fantasy.StreamPartTypeReasoningEnd,
								ID:               currentReasoningBlockID,
								ProviderMetadata: fantasy.ProviderMetadata{Name: metadata},
							}) {
								return
							}
						} else if part.ThoughtSignature != "" {
							metadata := &ReasoningMetadata{
								Signature: decodeThoughtSignature(part.ThoughtSignature),
								ToolID:    toolCallID,
							}
							if !emit(fantasy.StreamPart{
								Type: fantasy.StreamPartTypeReasoningStart,
								ID:   currentReasoningBlockID,
							}) {
								return
							}
							if !emit(fantasy.StreamPart{
								Type:             fantasy.StreamPartTypeReasoningEnd,
								ID:               currentReasoningBlockID,
								ProviderMetadata: fantasy.ProviderMetadata{Name: metadata},
							}) {
								return
							}
						}

						args, err := json.Marshal(part.FunctionCall.Args)
						if err != nil {
							emit(fantasy.StreamPart{
								Type:  fantasy.StreamPartTypeError,
								Error: err,
							})
							return
						}

						if !emit(fantasy.StreamPart{
							Type:         fantasy.StreamPartTypeToolInputStart,
							ID:           toolCallID,
							ToolCallName: part.FunctionCall.Name,
						}) {
							return
						}
						if !emit(fantasy.StreamPart{
							Type:  fantasy.StreamPartTypeToolInputDelta,
							ID:    toolCallID,
							Delta: string(args),
						}) {
							return
						}
						if !emit(fantasy.StreamPart{
							Type: fantasy.StreamPartTypeToolInputEnd,
							ID:   toolCallID,
						}) {
							return
						}
						if !emit(fantasy.StreamPart{
							Type:             fantasy.StreamPartTypeToolCall,
							ID:               toolCallID,
							ToolCallName:     part.FunctionCall.Name,
							ToolCallInput:    string(args),
							ProviderExecuted: false,
						}) {
							return
						}
						toolCalls = append(toolCalls, fantasy.ToolCallContent{
							ToolCallID:       toolCallID,
							ToolName:         part.FunctionCall.Name,
							Input:            string(args),
							ProviderExecuted: false,
						})
					}
				}
			}

			// usageMetadata is cumulative, so the latest non-zero chunk holds
			// the final totals.
			if chunk.UsageMetadata != nil && chunk.UsageMetadata.TotalTokenCount != 0 {
				currentUsage := g.mapUsage(chunk.UsageMetadata)
				usage = &currentUsage
			}

			if len(chunk.Candidates) > 0 && chunk.Candidates[0].FinishReason != "" {
				lastFinishReason = mapFinishReason(chunk.Candidates[0].FinishReason)
			}
		}

		if isActiveText {
			if !emit(fantasy.StreamPart{
				Type: fantasy.StreamPartTypeTextEnd,
				ID:   currentTextBlockID,
			}) {
				return
			}
		}
		if isActiveReasoning {
			if !emit(fantasy.StreamPart{
				Type: fantasy.StreamPartTypeReasoningEnd,
				ID:   currentReasoningBlockID,
			}) {
				return
			}
		}

		finishReason := lastFinishReason
		if len(toolCalls) > 0 {
			finishReason = fantasy.FinishReasonToolCalls
		} else if finishReason == "" {
			// Truncated stream: no candidate emitted a finishReason before
			// close. Surface as a retryable error.
			emit(fantasy.StreamPart{
				Type:  fantasy.StreamPartTypeError,
				Error: fantasy.NewIncompleteStreamError(),
			})
			return
		}

		var finalUsage fantasy.Usage
		if usage != nil {
			finalUsage = *usage
		}

		emit(fantasy.StreamPart{
			Type:         fantasy.StreamPartTypeFinish,
			Usage:        finalUsage,
			FinishReason: finishReason,
		})
	}, nil
}
