//go:build liteprovider

package openai

type responsesRequest struct {
	Model              string               `json:"model"`
	Input              []map[string]any     `json:"input"`
	Store              *bool                `json:"store,omitempty"`
	Include            []string             `json:"include,omitempty"`
	Reasoning          *responsesReasoning  `json:"reasoning,omitempty"`
	MaxOutputTokens    *int64               `json:"max_output_tokens,omitempty"`
	Temperature        *float64             `json:"temperature,omitempty"`
	TopP               *float64             `json:"top_p,omitempty"`
	MaxToolCalls       *int64               `json:"max_tool_calls,omitempty"`
	Metadata           map[string]string    `json:"metadata,omitempty"`
	ParallelToolCalls  *bool                `json:"parallel_tool_calls,omitempty"`
	User               *string              `json:"user,omitempty"`
	Instructions       *string              `json:"instructions,omitempty"`
	ServiceTier        string               `json:"service_tier,omitempty"`
	PromptCacheKey     *string              `json:"prompt_cache_key,omitempty"`
	SafetyIdentifier   *string              `json:"safety_identifier,omitempty"`
	TopLogprobs        *int64               `json:"top_logprobs,omitempty"`
	Tools              []map[string]any     `json:"tools,omitempty"`
	ToolChoice         any                  `json:"tool_choice,omitempty"`
	Text               *responsesTextConfig `json:"text,omitempty"`
	PreviousResponseID *string              `json:"previous_response_id,omitempty"`
	Stream             bool                 `json:"stream,omitempty"`
}

type responsesReasoning struct {
	Effort  string `json:"effort,omitempty"`
	Summary string `json:"summary,omitempty"`
}

type responsesTextConfig struct {
	Format *responsesTextFormat `json:"format,omitempty"`
}

type responsesTextFormat struct {
	Type        string         `json:"type"`
	Name        string         `json:"name,omitempty"`
	Description string         `json:"description,omitempty"`
	Schema      map[string]any `json:"schema,omitempty"`
	Strict      *bool          `json:"strict,omitempty"`
}

type responsesResponse struct {
	ID                string                     `json:"id"`
	Status            string                     `json:"status"`
	Output            []responsesOutputItem      `json:"output"`
	Usage             responsesUsageDetails      `json:"usage"`
	IncompleteDetails responsesIncompleteDetails `json:"incomplete_details"`
	Error             responsesError             `json:"error"`
}

type responsesOutputItem struct {
	Type             string                 `json:"type"`
	ID               string                 `json:"id"`
	Role             string                 `json:"role"`
	Content          []responsesContentPart `json:"content"`
	CallID           string                 `json:"call_id"`
	Name             string                 `json:"name"`
	Arguments        string                 `json:"arguments"`
	Summary          []responsesSummary     `json:"summary"`
	EncryptedContent string                 `json:"encrypted_content"`
	Action           *responsesAction       `json:"action"`
}

type responsesContentPart struct {
	Type        string                `json:"type"`
	Text        string                `json:"text"`
	Annotations []responsesAnnotation `json:"annotations"`
	Logprobs    []responsesLogprob    `json:"logprobs"`
}

type responsesAnnotation struct {
	Type       string `json:"type"`
	URL        string `json:"url"`
	Title      string `json:"title"`
	StartIndex int64  `json:"start_index"`
	EndIndex   int64  `json:"end_index"`
	FileID     string `json:"file_id"`
	Filename   string `json:"filename"`
	Index      int64  `json:"index"`
}

type responsesLogprob struct {
	Token   string  `json:"token"`
	Logprob float64 `json:"logprob"`
}

type responsesSummary struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type responsesUsageDetails struct {
	InputTokens        int64 `json:"input_tokens"`
	OutputTokens       int64 `json:"output_tokens"`
	InputTokensDetails struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	OutputTokensDetails struct {
		ReasoningTokens int64 `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
}

type responsesIncompleteDetails struct {
	Reason string `json:"reason"`
}

type responsesError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type responsesAction struct {
	Type    string            `json:"type"`
	Query   string            `json:"query"`
	Sources []responsesSource `json:"sources"`
}

type responsesSource struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}

type responsesEvent struct {
	Type         string               `json:"type"`
	Response     *responsesResponse   `json:"response"`
	OutputIndex  int64                `json:"output_index"`
	Item         *responsesOutputItem `json:"item"`
	ItemID       string               `json:"item_id"`
	Delta        string               `json:"delta"`
	SummaryIndex int64                `json:"summary_index"`
	Annotation   *responsesAnnotation `json:"annotation"`
	Code         string               `json:"code"`
	Message      string               `json:"message"`
}
