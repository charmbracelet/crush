//go:build liteprovider && !nogoogle

package google

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"charm.land/fantasy"
)

type generateContentResponse struct {
	Candidates    []wireCandidate `json:"candidates"`
	UsageMetadata *wireUsage      `json:"usageMetadata"`
}

type wireCandidate struct {
	Content      *wireContent `json:"content"`
	FinishReason string       `json:"finishReason"`
}

type wireUsage struct {
	PromptTokenCount        int64 `json:"promptTokenCount"`
	CandidatesTokenCount    int64 `json:"candidatesTokenCount"`
	ThoughtsTokenCount      int64 `json:"thoughtsTokenCount"`
	TotalTokenCount         int64 `json:"totalTokenCount"`
	ToolUsePromptTokenCount int64 `json:"toolUsePromptTokenCount"`
	CachedContentTokenCount int64 `json:"cachedContentTokenCount"`
}

// Generate implements fantasy.LanguageModel.
func (g *languageModel) Generate(ctx context.Context, call fantasy.Call) (*fantasy.Response, error) {
	return g.doGenerate(ctx, call, nil)
}

func (g *languageModel) doGenerate(ctx context.Context, call fantasy.Call, configure func(*generateContentRequest)) (*fantasy.Response, error) {
	req, warnings, err := g.prepareParams(call)
	if err != nil {
		return nil, err
	}
	if len(req.Contents) == 0 {
		return nil, fmt.Errorf("no messages to send")
	}
	if configure != nil {
		configure(req)
	}

	resp, err := g.send(ctx, call, req, false)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var parsed generateContentResponse
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, fantasy.WrapTransportError(err)
	}
	return g.mapResponse(&parsed, warnings)
}

func (g *languageModel) mapResponse(response *generateContentResponse, warnings []fantasy.CallWarning) (*fantasy.Response, error) {
	if len(response.Candidates) == 0 || response.Candidates[0].Content == nil {
		return nil, fmt.Errorf("no response from model")
	}

	var (
		content      []fantasy.Content
		finishReason fantasy.FinishReason
		hasToolCalls bool
		candidate    = response.Candidates[0]
	)

	for _, part := range candidate.Content.Parts {
		switch {
		case part.Text != "":
			if part.Thought {
				reasoningContent := fantasy.ReasoningContent{Text: part.Text}
				if part.ThoughtSignature != "" {
					reasoningContent.ProviderMetadata = fantasy.ProviderMetadata{
						Name: &ReasoningMetadata{Signature: decodeThoughtSignature(part.ThoughtSignature)},
					}
				}
				content = append(content, reasoningContent)
				continue
			}

			foundReasoning := false
			if part.ThoughtSignature != "" {
				metadata := &ReasoningMetadata{Signature: decodeThoughtSignature(part.ThoughtSignature)}
				// Attach the signature to the last reasoning content that does
				// not already carry one.
				for i := len(content) - 1; i >= 0; i-- {
					c := content[i]
					if c.GetType() != fantasy.ContentTypeReasoning {
						continue
					}
					reasoningContent, ok := fantasy.AsContentType[fantasy.ReasoningContent](c)
					if !ok {
						continue
					}
					if reasoningContent.ProviderMetadata == nil || reasoningContent.ProviderMetadata[Name] == nil {
						reasoningContent.ProviderMetadata = fantasy.ProviderMetadata{Name: metadata}
						content[i] = reasoningContent
						foundReasoning = true
						break
					}
				}
				if !foundReasoning {
					content = append(content, fantasy.ReasoningContent{
						ProviderMetadata: fantasy.ProviderMetadata{Name: metadata},
					})
				}
			}
			content = append(content, fantasy.TextContent{Text: part.Text})

		case part.FunctionCall != nil:
			input, err := json.Marshal(part.FunctionCall.Args)
			if err != nil {
				return nil, err
			}
			toolCallID := cmp.Or(part.FunctionCall.ID, g.options.toolCallIDFunc())
			foundReasoning := false
			if part.ThoughtSignature != "" {
				metadata := &ReasoningMetadata{
					Signature: decodeThoughtSignature(part.ThoughtSignature),
					ToolID:    toolCallID,
				}
				for i := len(content) - 1; i >= 0; i-- {
					c := content[i]
					if c.GetType() != fantasy.ContentTypeReasoning {
						continue
					}
					reasoningContent, ok := fantasy.AsContentType[fantasy.ReasoningContent](c)
					if !ok {
						continue
					}
					reasoningContent.ProviderMetadata = fantasy.ProviderMetadata{Name: metadata}
					content[i] = reasoningContent
					foundReasoning = true
					break
				}
				if !foundReasoning {
					content = append(content, fantasy.ReasoningContent{
						ProviderMetadata: fantasy.ProviderMetadata{Name: metadata},
					})
				}
			}
			content = append(content, fantasy.ToolCallContent{
				ToolCallID:       toolCallID,
				ToolName:         part.FunctionCall.Name,
				Input:            string(input),
				ProviderExecuted: false,
			})
			hasToolCalls = true

		default:
			// Silently skip unknown part types for forward compatibility.
		}
	}

	if hasToolCalls {
		finishReason = fantasy.FinishReasonToolCalls
	} else {
		finishReason = mapFinishReason(candidate.FinishReason)
	}

	return &fantasy.Response{
		Content:      content,
		Usage:        g.mapUsage(response.UsageMetadata),
		FinishReason: finishReason,
		Warnings:     warnings,
	}, nil
}

// mapFinishReason maps Google finish reasons to fantasy finish reasons.
func mapFinishReason(reason string) fantasy.FinishReason {
	switch reason {
	case "STOP":
		return fantasy.FinishReasonStop
	case "MAX_TOKENS":
		return fantasy.FinishReasonLength
	case "SAFETY", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "IMAGE_SAFETY":
		return fantasy.FinishReasonContentFilter
	case "RECITATION", "LANGUAGE", "MALFORMED_FUNCTION_CALL":
		return fantasy.FinishReasonError
	case "OTHER":
		return fantasy.FinishReasonOther
	default:
		return fantasy.FinishReasonUnknown
	}
}

// mapUsage maps Google's usage metadata to fantasy usage.
//
// Output tokens always include thoughts: downstream pricing never itemizes
// reasoning, so a surface that reports thoughts disjointly must be folded in
// here. Whether candidatesTokenCount already contains thoughtsTokenCount
// depends on the surface: AI Studio folds them in, Vertex reports them apart,
// and preview models have flipped between the two, so the totals decide per
// response:
//
//	prompt + candidates == total            → candidates already include thoughts
//	prompt + candidates + thoughts == total → thoughts are disjoint; add them
//
// toolUsePromptTokenCount counts as prompt in both sums. When neither equality
// holds (partial metadata), fall back to the backend's documented behavior:
// Vertex disjoint, AI Studio inclusive.
func (g *languageModel) mapUsage(usage *wireUsage) fantasy.Usage {
	if usage == nil {
		return fantasy.Usage{}
	}
	output := usage.CandidatesTokenCount
	reasoning := usage.ThoughtsTokenCount
	if reasoning > 0 {
		prompt := usage.PromptTokenCount + usage.ToolUsePromptTokenCount
		total := usage.TotalTokenCount
		switch {
		case prompt+output == total:
			// Candidates already include thoughts.
		case prompt+output+reasoning == total:
			// Thoughts are reported disjointly.
			output += reasoning
		case g.options.backend == backendVertex:
			output += reasoning
		}
	}
	return fantasy.Usage{
		InputTokens:         usage.PromptTokenCount,
		OutputTokens:        output,
		TotalTokens:         usage.TotalTokenCount,
		ReasoningTokens:     reasoning,
		CacheCreationTokens: 0,
		CacheReadTokens:     usage.CachedContentTokenCount,
	}
}

var googleContextPattern = regexp.MustCompile(`input token count.*?(\d+).*?exceeds.*?maximum.*?(\d+)`)

type apiErrorEnvelope struct {
	Error *apiError `json:"error"`
}

type apiError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Status  string `json:"status"`
}

func errorFromResponse(resp *http.Response) error {
	body := []byte{}
	if resp.Body != nil {
		read, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return fmt.Errorf("read error response body: %w", err)
		}
		body = read
	}

	var envelope apiErrorEnvelope
	if err := json.Unmarshal(body, &envelope); err == nil && envelope.Error != nil {
		code := cmp.Or(envelope.Error.Code, resp.StatusCode)
		providerErr := &fantasy.ProviderError{
			Message:         envelope.Error.Message,
			Title:           cmp.Or(fantasy.ErrorTitleForStatusCode(code), "provider request failed"),
			StatusCode:      code,
			ResponseBody:    body,
			ResponseHeaders: headerMap(resp.Header),
			ErrorType:       envelope.Error.Status,
		}
		if resp.Request != nil && resp.Request.URL != nil {
			providerErr.URL = resp.Request.URL.String()
		}
		if providerErr.Message == "" {
			providerErr.Message = resp.Status
		}
		parseContextTooLargeError(envelope.Error.Message, providerErr)
		return providerErr
	}

	providerErr := &fantasy.ProviderError{
		Message:         resp.Status,
		Title:           fantasy.ErrorTitleForStatusCode(resp.StatusCode),
		StatusCode:      resp.StatusCode,
		ResponseBody:    body,
		ResponseHeaders: headerMap(resp.Header),
	}
	if resp.Request != nil && resp.Request.URL != nil {
		providerErr.URL = resp.Request.URL.String()
	}
	return providerErr
}

func parseContextTooLargeError(message string, providerErr *fantasy.ProviderError) {
	matches := googleContextPattern.FindStringSubmatch(message)
	if matches == nil {
		return
	}
	providerErr.ContextTooLargeErr = true
	providerErr.ContextUsedTokens, _ = strconv.Atoi(matches[1])
	providerErr.ContextMaxTokens, _ = strconv.Atoi(matches[2])
}

func headerMap(in http.Header) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in)*2)
	for key, values := range in {
		if len(values) == 0 {
			continue
		}
		value := values[len(values)-1]
		out[key] = value
		out[strings.ToLower(key)] = value
	}
	return out
}
