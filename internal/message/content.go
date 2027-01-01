package message

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy/v2"
	"github.com/charmbracelet/crush/internal/mcpname"
	"github.com/charmbracelet/crush/internal/stringext"
	"github.com/charmbracelet/x/ansi"
)

type MessageRole string

const (
	Assistant MessageRole = "assistant"
	User      MessageRole = "user"
	System    MessageRole = "system"
	Tool      MessageRole = "tool"
)

// mediaLoadFailedPlaceholder is the text substituted for image data that
// cannot be decoded during session replay.
const mediaLoadFailedPlaceholder = "[Image data could not be loaded]"

type FinishReason string

const (
	FinishReasonEndTurn   FinishReason = "end_turn"
	FinishReasonMaxTokens FinishReason = "max_tokens"
	FinishReasonToolUse   FinishReason = "tool_use"
	FinishReasonCanceled  FinishReason = "canceled"
	FinishReasonError     FinishReason = "error"
	// FinishReasonContentFilter is a provider safety/refusal stop
	// (Anthropic stop_reason=refusal, OpenAI content_filter, etc.).
	// The TUI renders this as a REFUSED banner rather than a silent
	// empty turn.
	FinishReasonContentFilter FinishReason = "content_filter"

	// Should never happen
	FinishReasonUnknown FinishReason = "unknown"
)

type ContentPart interface {
	isPart()
}

// ResponsesReasoningData is the OpenAI Responses reasoning metadata kept in
// [ReasoningContent].ResponsesData. Its JSON shape matches the v1 SDK type
// this replaced, so rows persisted before the v2 migration still decode.
type ResponsesReasoningData struct {
	ItemID           string   `json:"item_id"`
	EncryptedContent *string  `json:"encrypted_content"`
	Summary          []string `json:"summary"`
}

// UnmarshalJSON reads both the plain object this package writes and the
// type-wrapped {"type":...,"data":{...}} object v1 fantasy wrote (its SDK
// type marshaled through fantasy's provider-options wrapper), so old rows
// keep their item id and encrypted content.
func (r *ResponsesReasoningData) UnmarshalJSON(data []byte) error {
	type plain ResponsesReasoningData
	var wrapped struct {
		Data *plain `json:"data"`
	}
	if err := json.Unmarshal(data, &wrapped); err == nil && wrapped.Data != nil {
		*r = ResponsesReasoningData(*wrapped.Data)
		return nil
	}
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	*r = ResponsesReasoningData(p)
	return nil
}

type ReasoningContent struct {
	Thinking         string                  `json:"thinking"`
	Signature        string                  `json:"signature"`
	ThoughtSignature string                  `json:"thought_signature"` // Used for google
	ToolID           string                  `json:"tool_id"`           // Used for openrouter google models
	ResponsesData    *ResponsesReasoningData `json:"responses_data"`
	RedactedData     string                  `json:"redacted_data,omitempty"`
	// Producer is the v2 fantasy Reasoning.Producer (api:model) that owns
	// Signature, ThoughtSignature, RedactedData and ResponsesData. Empty
	// on rows from before the v2 migration; the API is inferred from the
	// populated fields then.
	Producer   string `json:"producer,omitempty"`
	StartedAt  int64  `json:"started_at,omitempty"`
	FinishedAt int64  `json:"finished_at,omitempty"`
}

func (tc ReasoningContent) String() string {
	return tc.Thinking
}

// HasReplayData reports whether the reasoning must be sent back to the
// provider. Providers may return signed reasoning with no visible text,
// and dropping it changes the prefix their signatures are bound to.
func (tc ReasoningContent) HasReplayData() bool {
	return tc.Thinking != "" || tc.Signature != "" || tc.RedactedData != "" || tc.ThoughtSignature != "" || tc.ResponsesData != nil
}
func (ReasoningContent) isPart() {}

type TextContent struct {
	Text string `json:"text"`
	// Hidden marks generated user continuations that remain in model history.
	Hidden bool `json:"hidden,omitempty"`
	// Context is text sent to the model ahead of the prompt, such as host
	// context and user notes. It is stored so the replayed history matches
	// what the model saw, which signed thinking blocks depend on.
	Context string `json:"context,omitempty"`
	// Recovery is a field and not a part of its own, so that an older Crush
	// can still read the message.
	Recovery *Recovery `json:"recovery,omitempty"`
}

func (tc TextContent) String() string {
	return tc.Text
}

func (TextContent) isPart() {}

type ImageURLContent struct {
	URL    string `json:"url"`
	Detail string `json:"detail,omitempty"`
}

func (iuc ImageURLContent) String() string {
	return iuc.URL
}

func (ImageURLContent) isPart() {}

type BinaryContent struct {
	Path     string
	MIMEType string
	Data     []byte
}

func (bc BinaryContent) String(p catwalk.InferenceProvider) string {
	base64Encoded := base64.StdEncoding.EncodeToString(bc.Data)
	if p == catwalk.InferenceProviderOpenAI {
		return "data:" + bc.MIMEType + ";base64," + base64Encoded
	}
	return base64Encoded
}

func (BinaryContent) isPart() {}

type ToolCall struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Input            string `json:"input"`
	ProviderExecuted bool   `json:"provider_executed"`
	Finished         bool   `json:"finished"`
	// StartedAtMs is when the call first appeared, in Unix milliseconds.
	StartedAtMs int64 `json:"started_at_ms,omitempty"`
}

func (ToolCall) isPart() {}

type ToolResultOutcome string

const (
	ToolResultOutcomeDenied      ToolResultOutcome = "denied"
	ToolResultOutcomeCancelled   ToolResultOutcome = "cancelled"
	ToolResultOutcomeInterrupted ToolResultOutcome = "interrupted"
)

type ToolResult struct {
	ToolCallID string `json:"tool_call_id"`
	Name       string `json:"name"`
	Content    string `json:"content"`
	Data       string `json:"data"`
	MIMEType   string `json:"mime_type"`
	Metadata   string `json:"metadata"`
	IsError    bool   `json:"is_error"`
	// Outcome distinguishes user-initiated endings from tool failures.
	Outcome ToolResultOutcome `json:"outcome,omitempty"`
	// FinishedAtMs is when this reply was recorded, in Unix milliseconds.
	FinishedAtMs int64 `json:"finished_at_ms,omitempty"`
}

func (ToolResult) isPart() {}

type Finish struct {
	Reason  FinishReason `json:"reason"`
	Time    int64        `json:"time"`
	Message string       `json:"message,omitempty"`
	Details string       `json:"details,omitempty"`
}

func (Finish) isPart() {}

// ShellCommand stores a bang-mode shell command and its output as a
// distinct content part so it can be reconstructed on session restore.
type ShellCommand struct {
	Command  string `json:"command"`
	Output   string `json:"output"`
	ExitCode int    `json:"exit_code"`
}

func (ShellCommand) isPart() {}

// HasShellCommand reports whether the message contains any ShellCommand parts.
func (m *Message) HasShellCommand() bool {
	for _, part := range m.Parts {
		if _, ok := part.(ShellCommand); ok {
			return true
		}
	}
	return false
}

// IsPrompt reports whether the message is something the user typed.
func (m *Message) IsPrompt() bool {
	return m.Role == User && !m.HasShellCommand() && len(m.SubAgentReports()) == 0
}

// ShellCommands returns all ShellCommand parts from the message.
func (m *Message) ShellCommands() []ShellCommand {
	var cmds []ShellCommand
	for _, part := range m.Parts {
		if sc, ok := part.(ShellCommand); ok {
			cmds = append(cmds, sc)
		}
	}
	return cmds
}

// SubAgentReport stores the result a detached subagent or a finished
// background job reported back, as a distinct content part so the UI can
// render it as a report rather than as something the user typed. A set Job
// marks a job's report.
type SubAgentReport struct {
	Label  string `json:"label"`
	Output string `json:"output"`
	Failed bool   `json:"failed,omitempty"`
	// Model is provider/model, for display.
	Model string `json:"model,omitempty"`
	// MidTurn marks a report folded into a running turn alongside tool
	// results, where it needs a note telling the model to act on it.
	// It is stored so the replayed history matches what the model saw.
	MidTurn bool `json:"mid_turn,omitempty"`
	// Job is the ID of the background shell this reports on, set when the
	// report comes from a finished background job rather than a subagent.
	Job string `json:"job,omitempty"`
	// Instance is the Crush the job ran in, as job IDs repeat between them.
	Instance string `json:"instance,omitempty"`
}

func (SubAgentReport) isPart() {}

// MidTurnUserNote leads a user prompt folded into a running turn. On
// Anthropic it shares a user turn with the step's tool results, so without
// it the prompt reads as more tool output and the model carries on with its
// plan.
const MidTurnUserNote = "<system_reminder>The user sent the following message while you were working. Read it before your next action, decide whether it changes your plan, and address it as you continue.</system_reminder>\n\n"

// IsJob reports whether a finished background job sent the report, as
// opposed to a subagent.
func (r SubAgentReport) IsJob() bool { return r.Job != "" }

// PromptText is the report as the model reads it.
func (r SubAgentReport) PromptText() string {
	text := fmt.Sprintf("<subagent-report label=%q>\n%s\n</subagent-report>", r.Label, r.Output)
	from := fmt.Sprintf("subagent %q", r.Label)
	if r.IsJob() {
		text = fmt.Sprintf("<job-report id=%q label=%q>\n%s\n</job-report>", r.Job, r.Label, r.Output)
		from = "background job " + r.Job
	}
	if r.MidTurn {
		text += fmt.Sprintf("\n\n<system_reminder>The report above from %s arrived while you were working. It is not a message from the user. Read it before your next action and decide whether it changes your plan.</system_reminder>", from)
	}
	return text
}

// SameReport reports whether two parts carry the same report, ignoring how
// it was delivered.
func (r SubAgentReport) SameReport(other SubAgentReport) bool {
	r.MidTurn, other.MidTurn = false, false
	return r == other
}

// ParseSubAgentReportPrompt recovers a report from its PromptText, for
// places such as the prompt queue that only carry the text.
func ParseSubAgentReportPrompt(prompt string) (SubAgentReport, bool) {
	if attrs, output, ok := parseReportTag(prompt, "job-report", "id", "label"); ok {
		return SubAgentReport{Job: attrs[0], Label: attrs[1], Output: output}, true
	}
	if attrs, output, ok := parseReportTag(prompt, "subagent-report", "label"); ok {
		return SubAgentReport{Label: attrs[0], Output: output}, true
	}
	return SubAgentReport{}, false
}

// parseReportTag parses `<tag k1="v1" k2="v2">\nbody\n</tag>`, the shape
// PromptText writes, returning the unquoted values of keys in order.
func parseReportTag(s, tag string, keys ...string) (values []string, body string, ok bool) {
	rest, ok := strings.CutPrefix(s, "<"+tag)
	if !ok {
		return nil, "", false
	}
	for _, key := range keys {
		if rest, ok = strings.CutPrefix(rest, " "+key+"="); !ok {
			return nil, "", false
		}
		quoted, err := strconv.QuotedPrefix(rest)
		if err != nil {
			return nil, "", false
		}
		value, err := strconv.Unquote(quoted)
		if err != nil {
			return nil, "", false
		}
		values = append(values, value)
		rest = rest[len(quoted):]
	}
	if rest, ok = strings.CutPrefix(rest, ">\n"); !ok {
		return nil, "", false
	}
	return values, strings.TrimSuffix(rest, "\n</"+tag+">"), true
}

// HasSubAgentReport reports whether the message contains any SubAgentReport parts.
func (m *Message) HasSubAgentReport() bool {
	for _, part := range m.Parts {
		if _, ok := part.(SubAgentReport); ok {
			return true
		}
	}
	return false
}

// SubAgentReports returns all SubAgentReport parts from the message.
func (m *Message) SubAgentReports() []SubAgentReport {
	var reports []SubAgentReport
	for _, part := range m.Parts {
		if r, ok := part.(SubAgentReport); ok {
			reports = append(reports, r)
		}
	}
	return reports
}

// DispatchReports returns the message's subagent reports, leaving out the
// ones background jobs sent, for code that tracks dispatched subagents.
func (m *Message) DispatchReports() []SubAgentReport {
	var reports []SubAgentReport
	for _, r := range m.SubAgentReports() {
		if !r.IsJob() {
			reports = append(reports, r)
		}
	}
	return reports
}

type Message struct {
	ID                      string
	Role                    MessageRole
	SessionID               string
	Parts                   []ContentPart
	Model                   string
	ModelName               string
	Provider                string
	CreatedAt               int64
	UpdatedAt               int64
	IsSummaryMessage        bool
	PrismModelID            string
	PrismModelName          string
	PrismModelEffortID      string
	PrismModelEffortName    string
	PrismHypercreditSavings *float64
	PrismDollarSavings      *float64
}

func (m *Message) Content() TextContent {
	for _, part := range m.Parts {
		if c, ok := part.(TextContent); ok {
			return c
		}
	}
	return TextContent{}
}

// ReasoningContent returns the first reasoning part that has visible text,
// or the first reasoning part when none does. Redacted blocks have no text
// and must not hide the thinking that follows them.
func (m *Message) ReasoningContent() ReasoningContent {
	var first *ReasoningContent
	for _, part := range m.Parts {
		if c, ok := part.(ReasoningContent); ok {
			if c.Thinking != "" {
				return c
			}
			if first == nil {
				first = &c
			}
		}
	}
	if first != nil {
		return *first
	}
	return ReasoningContent{}
}

func (m *Message) ImageURLContent() []ImageURLContent {
	imageURLContents := make([]ImageURLContent, 0)
	for _, part := range m.Parts {
		if c, ok := part.(ImageURLContent); ok {
			imageURLContents = append(imageURLContents, c)
		}
	}
	return imageURLContents
}

func (m *Message) BinaryContent() []BinaryContent {
	binaryContents := make([]BinaryContent, 0)
	for _, part := range m.Parts {
		if c, ok := part.(BinaryContent); ok {
			binaryContents = append(binaryContents, c)
		}
	}
	return binaryContents
}

func (m *Message) ToolCalls() []ToolCall {
	toolCalls := make([]ToolCall, 0)
	for _, part := range m.Parts {
		if c, ok := part.(ToolCall); ok {
			toolCalls = append(toolCalls, c)
		}
	}
	return toolCalls
}

func (m *Message) ToolResults() []ToolResult {
	toolResults := make([]ToolResult, 0)
	for _, part := range m.Parts {
		if c, ok := part.(ToolResult); ok {
			toolResults = append(toolResults, c)
		}
	}
	return toolResults
}

func (m *Message) IsFinished() bool {
	for _, part := range m.Parts {
		if _, ok := part.(Finish); ok {
			return true
		}
	}
	return false
}

func (m *Message) FinishPart() *Finish {
	for _, part := range m.Parts {
		if c, ok := part.(Finish); ok {
			return &c
		}
	}
	return nil
}

func (m *Message) FinishReason() FinishReason {
	for _, part := range m.Parts {
		if c, ok := part.(Finish); ok {
			return c.Reason
		}
	}
	return ""
}

// IsErrorLike reports whether the message finished with an error-style
// banner (a real error or a provider safety refusal). The TUI renders
// both through the same banner path.
func (m *Message) IsErrorLike() bool {
	switch m.FinishReason() {
	case FinishReasonError, FinishReasonContentFilter:
		return true
	}
	return false
}

// IsTruncated reports whether the model stopped because it ran out of
// output tokens instead of completing the response on its own terms.
// The TUI renders this as a TRUNCATED banner, alongside the
// error-style banners, so a response that stops mid-sentence is never
// mistaken for a complete one.
func (m *Message) IsTruncated() bool {
	return m.FinishReason() == FinishReasonMaxTokens
}

// HasReasoningAwaitingAnswer reports whether the message has reasoning but
// no answer text yet and has not finished. The reasoning itself may already
// be over; see [Message.IsStreamingReasoning].
func (m *Message) HasReasoningAwaitingAnswer() bool {
	return m.ReasoningContent().Thinking != "" && m.Content().Text == "" && !m.IsFinished()
}

// IsStreamingReasoning reports whether reasoning is arriving right now.
func (m *Message) IsStreamingReasoning() bool {
	r := m.ReasoningContent()
	return r.Thinking != "" && r.FinishedAt == 0 && !m.IsFinished()
}

func (m *Message) AppendContent(delta string) {
	found := false
	for i, part := range m.Parts {
		if c, ok := part.(TextContent); ok {
			c.Text += delta
			m.Parts[i] = c
			found = true
		}
	}
	if !found {
		m.Parts = append(m.Parts, TextContent{Text: delta})
	}
}

func (m *Message) AppendReasoningContent(delta string) int {
	if i := m.textReasoning(); i >= 0 {
		c := m.Parts[i].(ReasoningContent)
		c.Thinking += delta
		m.Parts[i] = c
		return i
	}
	m.Parts = append(m.Parts, ReasoningContent{
		Thinking:  delta,
		StartedAt: time.Now().Unix(),
	})
	return len(m.Parts) - 1
}

// textReasoning returns the index of the first reasoning part that is not a
// redacted block, or -1. Redacted blocks are opaque and take no text or
// signature.
func (m *Message) textReasoning() int {
	for i, part := range m.Parts {
		if c, ok := part.(ReasoningContent); ok && c.RedactedData == "" {
			return i
		}
	}
	return -1
}

// AppendThoughtSignature and the appenders below return the index of the
// part they wrote to.
func (m *Message) AppendThoughtSignature(signature string, toolCallID string) int {
	for i, part := range m.Parts {
		if c, ok := part.(ReasoningContent); ok {
			c.ThoughtSignature += signature
			c.ToolID = cmp.Or(toolCallID, c.ToolID)
			m.Parts[i] = c
			return i
		}
	}
	m.Parts = append(m.Parts, ReasoningContent{ThoughtSignature: signature, ToolID: toolCallID})
	return len(m.Parts) - 1
}

func (m *Message) AppendReasoningSignature(signature string) int {
	if i := m.textReasoning(); i >= 0 {
		c := m.Parts[i].(ReasoningContent)
		c.Signature += signature
		m.Parts[i] = c
		return i
	}
	m.Parts = append(m.Parts, ReasoningContent{Signature: signature})
	return len(m.Parts) - 1
}

// AppendRedactedReasoning stores a redacted thinking block, which has no
// text. It fills the empty reasoning part the block started, if any; blocks
// are never merged because each is replayed as one. Block metadata arrives in
// order once the text has streamed, so thinking that is still unsigned belongs
// to a later block and the redacted one goes ahead of it.
func (m *Message) AppendRedactedReasoning(data string) int {
	redacted := ReasoningContent{RedactedData: data}
	for i := len(m.Parts) - 1; i >= 0; i-- {
		c, ok := m.Parts[i].(ReasoningContent)
		if !ok {
			continue
		}
		if c.Signature != "" || c.RedactedData != "" {
			break
		}
		if c.Thinking != "" {
			m.Parts = slices.Insert(m.Parts, i, ContentPart(redacted))
			return i
		}
		c.RedactedData = data
		m.Parts[i] = c
		return i
	}
	m.Parts = append(m.Parts, redacted)
	return len(m.Parts) - 1
}

// SetReasoningEncrypted stores the encrypted form of the reasoning whose text
// was streamed, on the same part, since both are replayed as one block.
func (m *Message) SetReasoningEncrypted(data string) int {
	if i := m.textReasoning(); i >= 0 {
		c := m.Parts[i].(ReasoningContent)
		c.RedactedData = data
		m.Parts[i] = c
		return i
	}
	m.Parts = append(m.Parts, ReasoningContent{RedactedData: data})
	return len(m.Parts) - 1
}

// SetReasoningToolID records the provider's id of the reasoning part at i,
// which OpenRouter's Gemini models use to pair it with a tool call. An empty
// id or an index that holds no reasoning is ignored.
func (m *Message) SetReasoningToolID(i int, id string) {
	if id == "" || i < 0 || i >= len(m.Parts) {
		return
	}
	if c, ok := m.Parts[i].(ReasoningContent); ok {
		c.ToolID = id
		m.Parts[i] = c
	}
}

// SetReasoningResponsesData stores the replay data of a Responses reasoning
// item. An item without a summary streams no text, so it may have no part yet.
func (m *Message) SetReasoningResponsesData(data *ResponsesReasoningData) {
	for i, part := range m.Parts {
		if c, ok := part.(ReasoningContent); ok {
			c.ResponsesData = data
			m.Parts[i] = c
			return
		}
	}
	m.Parts = append(m.Parts, ReasoningContent{ResponsesData: data})
}

// SetReasoningProducer records the v2 producer (api:model) that owns the
// reasoning parts' replay data. A response's reasoning all comes from one
// producer, so every reasoning part takes it.
func (m *Message) SetReasoningProducer(producer string) {
	for i, part := range m.Parts {
		if c, ok := part.(ReasoningContent); ok {
			c.Producer = producer
			m.Parts[i] = c
		}
	}
}

// FinishThinking marks every reasoning part that is still open as finished.
// A redacted block may come before the visible thinking, so the first part is
// not always the one being timed.
func (m *Message) FinishThinking() {
	for i, part := range m.Parts {
		if c, ok := part.(ReasoningContent); ok && c.FinishedAt == 0 {
			c.FinishedAt = time.Now().Unix()
			m.Parts[i] = c
		}
	}
}

func (m *Message) ThinkingDuration() time.Duration {
	reasoning := m.ReasoningContent()
	if reasoning.StartedAt == 0 {
		return 0
	}

	endTime := reasoning.FinishedAt
	if endTime == 0 {
		endTime = time.Now().Unix()
	}

	return time.Duration(endTime-reasoning.StartedAt) * time.Second
}

func (m *Message) FinishToolCall(toolCallID string) {
	for i, part := range m.Parts {
		if c, ok := part.(ToolCall); ok {
			if c.ID == toolCallID {
				m.Parts[i] = ToolCall{
					ID:          c.ID,
					Name:        c.Name,
					Input:       c.Input,
					Finished:    true,
					StartedAtMs: c.StartedAtMs,
				}
				return
			}
		}
	}
}

// API names v2 producers use for reasoning, as passed to
// [fantasy.ProducerOf]. They match the API constants of fantasy/v2's
// messages, responses and generatecontent packages.
const (
	apiMessages        = "messages"
	apiResponses       = "responses"
	apiGenerateContent = "generatecontent"
)

// producer is the v2 Reasoning.Producer for this reasoning: the persisted
// value when present, otherwise inferred from the replay data, bound to the
// model that made the message. Responses replays reasoning only to the
// exact model; the other APIs accept signed reasoning across their models.
func (tc ReasoningContent) producer(model string) string {
	if tc.Producer != "" {
		return tc.Producer
	}
	switch {
	case tc.ResponsesData != nil:
		return fantasy.ProducerOf(apiResponses, model)
	case tc.ThoughtSignature != "":
		return fantasy.ProducerOf(apiGenerateContent, model)
	case tc.Signature != "" || tc.RedactedData != "":
		return fantasy.ProducerOf(apiMessages, model)
	}
	return ""
}

// toReasoning maps stored reasoning to a v2 reasoning part. Signature and
// RedactedData hold opaque provider strings; v2 stores them as those
// strings' bytes, so they are not decoded. ThoughtSignature is base64 (v1's
// google provider encoded it) and is decoded to the raw bytes v2 holds.
func (tc ReasoningContent) toReasoning(model string) fantasy.Part {
	r := &fantasy.Reasoning{
		Text:     tc.Thinking,
		Producer: tc.producer(model),
	}
	switch {
	case tc.ResponsesData != nil:
		r.ID = tc.ResponsesData.ItemID
		if tc.ResponsesData.EncryptedContent != nil {
			r.Encrypted = []byte(*tc.ResponsesData.EncryptedContent)
		}
		if r.Text == "" {
			var summaries []string
			for _, s := range tc.ResponsesData.Summary {
				if s != "" {
					summaries = append(summaries, s)
				}
			}
			r.Text = strings.Join(summaries, "\n\n")
		}
	case tc.ThoughtSignature != "":
		r.Signature = decodeThoughtSignature(tc.ThoughtSignature)
	case tc.Signature != "":
		r.Signature = []byte(tc.Signature)
	case tc.RedactedData != "":
		r.Encrypted = []byte(tc.RedactedData)
	}
	r.ID = cmp.Or(r.ID, tc.ToolID)
	return fantasy.Part{Kind: fantasy.PartReasoning, Reasoning: r}
}

// decodeThoughtSignature reverses the base64 encoding v1's google provider
// stored Gemini thought signatures with. A damaged signature yields nothing
// rather than bytes the API would reject.
func decodeThoughtSignature(sig string) []byte {
	decoded, err := base64.StdEncoding.DecodeString(sig)
	if err != nil {
		decoded, err = base64.URLEncoding.DecodeString(sig)
	}
	if err != nil || len(decoded) == 0 {
		return nil
	}
	return decoded
}

// toolCallPart maps a stored tool call to a v2 tool call part. v2 requires
// Input to be valid JSON: empty arguments become {}, and arguments that do
// not parse are kept verbatim as a JSON string with Invalid set, v2's
// convention for a call the model never finished writing.
func toolCallPart(call ToolCall) fantasy.Part {
	tc := fantasy.ToolCall{
		ID:   call.ID,
		Name: mcpname.WireSafe(call.Name),
	}
	switch {
	case strings.TrimSpace(call.Input) == "":
		tc.Input = jsontext.Value("{}")
	case json.Valid([]byte(call.Input)):
		tc.Input = jsontext.Value(call.Input)
	default:
		tc.Invalid = true
		tc.Input, _ = jsontext.AppendQuote(nil, call.Input)
	}
	return fantasy.ToolCallPart(tc)
}

// toolResultPart maps a stored tool result to a v2 tool result part. Tool
// media is stored base64-encoded and becomes a file part; damaged media is
// replaced with text rather than handed to the provider. The name matches
// the cleaned name the tool call was sent with.
func toolResultPart(result ToolResult) fantasy.Part {
	name := result.Name
	if name != "" {
		name = mcpname.WireSafe(name)
	}
	tr := fantasy.ToolResult{
		CallID:  result.ToolCallID,
		Name:    name,
		IsError: result.IsError,
	}
	switch {
	case result.IsError:
		tr.Parts = []fantasy.Part{fantasy.TextPart(result.Content)}
	case result.Data != "" && stringext.IsValidBase64(result.Data):
		decoded, _ := base64.StdEncoding.DecodeString(result.Data)
		tr.Parts = []fantasy.Part{fantasy.FilePart(result.MIMEType, decoded)}
	case result.Data != "":
		tr.Parts = []fantasy.Part{fantasy.TextPart(mediaLoadFailedPlaceholder)}
	default:
		tr.Parts = []fantasy.Part{fantasy.TextPart(result.Content)}
	}
	return fantasy.ToolResultPart(tr)
}

// AddToolCall adds or replaces a tool call by ID, keeping the time the
// call started running.
func (m *Message) AddToolCall(tc ToolCall) {
	for i, part := range m.Parts {
		if c, ok := part.(ToolCall); ok && c.ID == tc.ID {
			tc.StartedAtMs = cmp.Or(tc.StartedAtMs, c.StartedAtMs)
			m.Parts[i] = tc
			return
		}
	}
	m.Parts = append(m.Parts, tc)
}

// StartToolCall records when the tool call started running. Calls only
// run once the whole response has streamed, and calls that cannot run in
// parallel wait their turn, so this is later than when the call first
// appeared. Reports whether the call was found.
func (m *Message) StartToolCall(toolCallID string, atMs int64) bool {
	for i, part := range m.Parts {
		if c, ok := part.(ToolCall); ok && c.ID == toolCallID {
			c.StartedAtMs = atMs
			m.Parts[i] = c
			return true
		}
	}
	return false
}

func (m *Message) SetToolCalls(tc []ToolCall) {
	// remove any existing tool call part it could have multiple
	parts := make([]ContentPart, 0)
	for _, part := range m.Parts {
		if _, ok := part.(ToolCall); ok {
			continue
		}
		parts = append(parts, part)
	}
	m.Parts = parts
	for _, toolCall := range tc {
		m.Parts = append(m.Parts, toolCall)
	}
}

func (m *Message) AddToolResult(tr ToolResult) {
	m.Parts = append(m.Parts, tr)
}

func (m *Message) SetToolResults(tr []ToolResult) {
	for _, toolResult := range tr {
		m.Parts = append(m.Parts, toolResult)
	}
}

// Clone returns a deep copy of the message with an independent Parts slice.
// This prevents race conditions when the message is modified concurrently.
func (m *Message) Clone() Message {
	clone := *m
	clone.Parts = make([]ContentPart, len(m.Parts))
	copy(clone.Parts, m.Parts)
	return clone
}

// ResetStreamedContent removes all parts that were added during streaming
// (text, reasoning, tool calls, finish) so the message is ready for a
// retry. Non-streamed parts (images, binary attachments, tool results,
// shell commands) are preserved.
func (m *Message) ResetStreamedContent() {
	kept := m.Parts[:0]
	for _, part := range m.Parts {
		switch part.(type) {
		case TextContent, ReasoningContent, ToolCall, Finish:
			// Drop streamed parts.
		default:
			kept = append(kept, part)
		}
	}
	m.Parts = kept
}

func (m *Message) AddFinish(reason FinishReason, message, details string) {
	m.AddFinishAt(reason, message, details, time.Now().Unix())
}

// AddFinishAt is AddFinish with an explicit timestamp, for backdating a
// repaired turn so response-time statistics stay honest.
func (m *Message) AddFinishAt(reason FinishReason, message, details string, at int64) {
	// remove any existing finish part
	for i, part := range m.Parts {
		if _, ok := part.(Finish); ok {
			m.Parts = slices.Delete(m.Parts, i, i+1)
			break
		}
	}
	m.Parts = append(m.Parts, Finish{Reason: reason, Time: at, Message: message, Details: details})
}

func (m *Message) AddImageURL(url, detail string) {
	m.Parts = append(m.Parts, ImageURLContent{URL: url, Detail: detail})
}

func (m *Message) AddBinary(mimeType string, data []byte) {
	m.Parts = append(m.Parts, BinaryContent{MIMEType: mimeType, Data: data})
}

func PromptWithTextAttachments(prompt string, attachments []Attachment) string {
	var sb strings.Builder
	sb.WriteString(prompt)
	addedAttachments := false
	for _, content := range attachments {
		if !content.IsText() {
			continue
		}
		if !addedAttachments {
			sb.WriteString("\n<system_info>The files below have been attached by the user, consider them in your response</system_info>\n")
			addedAttachments = true
		}
		if content.FilePath != "" {
			fmt.Fprintf(&sb, "<file path='%s'>\n", content.FilePath)
		} else {
			sb.WriteString("<file>\n")
		}
		sb.WriteString("\n")
		sb.Write(content.Content)
		sb.WriteString("\n</file>\n")
	}
	return sb.String()
}

// ToAIMessage returns the message as v2 fantasy messages, for replaying to
// a model. The system role has no v2 message: system prompts travel apart
// from the messages, so it produces nothing.
func (m *Message) ToAIMessage() []fantasy.Message {
	var messages []fantasy.Message
	switch m.Role {
	case User:
		var parts []fantasy.Part
		text := m.Content().Text
		var textAttachments []Attachment
		for _, content := range m.BinaryContent() {
			if !strings.HasPrefix(content.MIMEType, "text/") {
				continue
			}
			textAttachments = append(textAttachments, Attachment{
				FilePath: content.Path,
				MimeType: content.MIMEType,
				Content:  content.Data,
			})
		}
		text = m.Content().Context + PromptWithTextAttachments(text, textAttachments)
		// Include subagent and job reports as context for the agent. The part
		// carries the label and body separately so the UI can render
		// them; the model sees them as one tagged block.
		for _, r := range m.SubAgentReports() {
			reportText := r.PromptText()
			if text != "" {
				text += "\n\n" + reportText
			} else {
				text = reportText
			}
		}
		// Include bang-mode shell commands as context for the agent.
		for _, sc := range m.ShellCommands() {
			shellText := fmt.Sprintf("$ %s\n%s\n(exit code %d)", sc.Command, ansi.Strip(sc.Output), sc.ExitCode)
			if text != "" {
				text += "\n\n" + shellText
			} else {
				text = shellText
			}
		}
		if strings.TrimSpace(text) != "" {
			parts = append(parts, fantasy.TextPart(text))
		}
		for _, content := range m.BinaryContent() {
			// skip text attachements
			if strings.HasPrefix(content.MIMEType, "text/") {
				continue
			}
			file := fantasy.FilePart(content.MIMEType, content.Data)
			file.File.Name = content.Path
			parts = append(parts, file)
		}
		messages = append(messages, fantasy.Message{
			Role:  fantasy.RoleUser,
			Parts: parts,
		})
	case Assistant:
		var parts []fantasy.Part
		text := m.Content().Text
		// v2 reasoning carries its own signature, encrypted and item data;
		// it only replays to the producer that made it.
		for _, part := range m.Parts {
			reasoning, ok := part.(ReasoningContent)
			if !ok || !reasoning.HasReplayData() {
				continue
			}
			parts = append(parts, reasoning.toReasoning(m.Model))
		}
		if strings.TrimSpace(text) != "" {
			parts = append(parts, fantasy.TextPart(text))
		}
		// Saved names may predate tool-name cleaning. Provider-executed
		// calls have no v2 tool call: server-side tools replay as Provider
		// parts holding the raw item, which is not stored here.
		for _, call := range m.ToolCalls() {
			if call.ProviderExecuted {
				continue
			}
			parts = append(parts, toolCallPart(call))
		}
		messages = append(messages, fantasy.Message{
			Role:  fantasy.RoleAssistant,
			Parts: parts,
		})
	case Tool:
		var parts []fantasy.Part
		for _, result := range m.ToolResults() {
			parts = append(parts, toolResultPart(result))
		}
		messages = append(messages, fantasy.Message{
			Role:  fantasy.RoleTool,
			Parts: parts,
		})
	}
	return messages
}
