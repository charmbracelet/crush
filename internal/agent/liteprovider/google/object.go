//go:build liteprovider && !nogoogle

package google

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"

	"charm.land/fantasy"
	"charm.land/fantasy/object"
	"charm.land/fantasy/schema"

	"github.com/charmbracelet/crush/internal/agent/liteprovider/sse"
)

// GenerateObject implements fantasy.LanguageModel.
func (g *languageModel) GenerateObject(ctx context.Context, call fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
	switch g.objectMode {
	case fantasy.ObjectModeText:
		return object.GenerateWithText(ctx, g, call)
	case fantasy.ObjectModeTool:
		return object.GenerateWithTool(ctx, g, call)
	default:
		return g.generateObjectWithJSONMode(ctx, call)
	}
}

// StreamObject implements fantasy.LanguageModel.
func (g *languageModel) StreamObject(ctx context.Context, call fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) {
	switch g.objectMode {
	case fantasy.ObjectModeTool:
		return object.StreamWithTool(ctx, g, call)
	case fantasy.ObjectModeText:
		return object.StreamWithText(ctx, g, call)
	default:
		return g.streamObjectWithJSONMode(ctx, call)
	}
}

func (g *languageModel) generateObjectWithJSONMode(ctx context.Context, call fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
	jsonSchemaMap := schema.ToMap(call.Schema)

	fantasyCall := fantasy.Call{
		Prompt:           call.Prompt,
		MaxOutputTokens:  call.MaxOutputTokens,
		Temperature:      call.Temperature,
		TopP:             call.TopP,
		TopK:             call.TopK,
		PresencePenalty:  call.PresencePenalty,
		FrequencyPenalty: call.FrequencyPenalty,
		ProviderOptions:  call.ProviderOptions,
	}

	response, err := g.doGenerate(ctx, fantasyCall, func(req *generateContentRequest) {
		req.GenerationConfig.ResponseMIMEType = "application/json"
		req.GenerationConfig.ResponseJSONSchema = jsonSchemaMap
	})
	if err != nil {
		return nil, err
	}

	jsonText := response.Content.Text()
	if jsonText == "" {
		return nil, &fantasy.NoObjectGeneratedError{
			RawText:      "",
			ParseError:   fmt.Errorf("no text content in response"),
			Usage:        response.Usage,
			FinishReason: response.FinishReason,
		}
	}

	var obj any
	if call.RepairText != nil {
		obj, err = schema.ParseAndValidateWithRepair(ctx, jsonText, call.Schema, call.RepairText)
	} else {
		obj, err = schema.ParseAndValidate(jsonText, call.Schema)
	}
	if err != nil {
		if nogErr, ok := err.(*fantasy.NoObjectGeneratedError); ok {
			nogErr.Usage = response.Usage
			nogErr.FinishReason = response.FinishReason
		}
		return nil, err
	}

	return &fantasy.ObjectResponse{
		Object:           obj,
		RawText:          jsonText,
		Usage:            response.Usage,
		FinishReason:     response.FinishReason,
		Warnings:         response.Warnings,
		ProviderMetadata: response.ProviderMetadata,
	}, nil
}

func (g *languageModel) streamObjectWithJSONMode(ctx context.Context, call fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) {
	jsonSchemaMap := schema.ToMap(call.Schema)

	fantasyCall := fantasy.Call{
		Prompt:           call.Prompt,
		MaxOutputTokens:  call.MaxOutputTokens,
		Temperature:      call.Temperature,
		TopP:             call.TopP,
		TopK:             call.TopK,
		PresencePenalty:  call.PresencePenalty,
		FrequencyPenalty: call.FrequencyPenalty,
		ProviderOptions:  call.ProviderOptions,
	}

	req, warnings, err := g.prepareParams(fantasyCall)
	if err != nil {
		return nil, err
	}
	if len(req.Contents) == 0 {
		return nil, fmt.Errorf("no messages to send")
	}
	req.GenerationConfig.ResponseMIMEType = "application/json"
	req.GenerationConfig.ResponseJSONSchema = jsonSchemaMap

	resp, err := g.send(ctx, fantasyCall, req, true)
	if err != nil {
		return nil, err
	}

	return func(yield func(fantasy.ObjectStreamPart) bool) {
		defer resp.Body.Close()

		if len(warnings) > 0 {
			if !yield(fantasy.ObjectStreamPart{
				Type:     fantasy.ObjectStreamPartTypeObject,
				Warnings: warnings,
			}) {
				return
			}
		}

		var (
			accumulated      string
			lastParsedObject any
			usage            *fantasy.Usage
			lastFinishReason fantasy.FinishReason
			streamErr        error
		)

		decoder := sse.NewDecoder(resp.Body)
		for {
			event, err := decoder.Next()
			if err != nil {
				if errors.Is(err, io.EOF) {
					break
				}
				streamErr = fantasy.WrapTransportError(err)
				yield(fantasy.ObjectStreamPart{
					Type:  fantasy.ObjectStreamPartTypeError,
					Error: streamErr,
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
					if part.Text == "" || part.Thought {
						continue
					}
					accumulated += part.Text

					obj, state, parseErr := schema.ParsePartialJSON(accumulated)
					if state == schema.ParseStateSuccessful || state == schema.ParseStateRepaired {
						if err := schema.ValidateAgainstSchema(obj, call.Schema); err == nil {
							if !reflect.DeepEqual(obj, lastParsedObject) {
								if !yield(fantasy.ObjectStreamPart{
									Type:   fantasy.ObjectStreamPartTypeObject,
									Object: obj,
								}) {
									return
								}
								lastParsedObject = obj
							}
						}
					}

					if state == schema.ParseStateFailed && call.RepairText != nil {
						repairedText, repairErr := call.RepairText(ctx, accumulated, parseErr)
						if repairErr == nil {
							obj2, state2, _ := schema.ParsePartialJSON(repairedText)
							if (state2 == schema.ParseStateSuccessful || state2 == schema.ParseStateRepaired) &&
								schema.ValidateAgainstSchema(obj2, call.Schema) == nil {
								if !reflect.DeepEqual(obj2, lastParsedObject) {
									if !yield(fantasy.ObjectStreamPart{
										Type:   fantasy.ObjectStreamPartTypeObject,
										Object: obj2,
									}) {
										return
									}
									lastParsedObject = obj2
								}
							}
						}
					}
				}
			}

			if chunk.UsageMetadata != nil && chunk.UsageMetadata.TotalTokenCount != 0 {
				currentUsage := g.mapUsage(chunk.UsageMetadata)
				usage = &currentUsage
			}

			if len(chunk.Candidates) > 0 && chunk.Candidates[0].FinishReason != "" {
				lastFinishReason = mapFinishReason(chunk.Candidates[0].FinishReason)
			}
		}

		if streamErr == nil && lastParsedObject != nil {
			if lastFinishReason == "" {
				yield(fantasy.ObjectStreamPart{
					Type:  fantasy.ObjectStreamPartTypeError,
					Error: fantasy.NewIncompleteStreamError(),
				})
				return
			}

			var finalUsage fantasy.Usage
			if usage != nil {
				finalUsage = *usage
			}
			yield(fantasy.ObjectStreamPart{
				Type:         fantasy.ObjectStreamPartTypeFinish,
				Usage:        finalUsage,
				FinishReason: lastFinishReason,
			})
		} else if streamErr == nil && lastParsedObject == nil {
			var finalUsage fantasy.Usage
			if usage != nil {
				finalUsage = *usage
			}
			yield(fantasy.ObjectStreamPart{
				Type: fantasy.ObjectStreamPartTypeError,
				Error: &fantasy.NoObjectGeneratedError{
					RawText:      accumulated,
					ParseError:   fmt.Errorf("no valid object generated in stream"),
					Usage:        finalUsage,
					FinishReason: lastFinishReason,
				},
			})
		}
	}, nil
}
