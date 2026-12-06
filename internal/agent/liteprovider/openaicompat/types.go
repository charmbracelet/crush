//go:build liteprovider

package openaicompat

import (
	"encoding/json"

	"charm.land/fantasy"

	"github.com/charmbracelet/crush/internal/agent/liteprovider/openai"
)

// Name is the name of the OpenAI-compatible provider.
const Name = "openai-compat"

// Global type identifiers for OpenAI-compatible provider data.
const (
	TypeProviderOptions    = Name + ".options"
	TypeContentExtraFields = Name + ".content_extra_fields"
)

func init() {
	fantasy.RegisterProviderType(TypeProviderOptions, func(data []byte) (fantasy.ProviderOptionsData, error) {
		var v ProviderOptions
		if err := json.Unmarshal(data, &v); err != nil {
			return nil, err
		}
		return &v, nil
	})
	fantasy.RegisterProviderType(TypeContentExtraFields, func(data []byte) (fantasy.ProviderOptionsData, error) {
		var v ContentExtraFields
		if err := json.Unmarshal(data, &v); err != nil {
			return nil, err
		}
		return &v, nil
	})
}

// ProviderOptions represents additional options for the OpenAI-compatible
// provider.
type ProviderOptions struct {
	User            *string                 `json:"user"`
	ReasoningEffort *openai.ReasoningEffort `json:"reasoning_effort"`
	ExtraBody       map[string]any          `json:"extra_body,omitempty"`
}

// Options implements the ProviderOptions interface.
func (*ProviderOptions) Options() {}

// MarshalJSON implements custom JSON marshaling with type info.
func (o ProviderOptions) MarshalJSON() ([]byte, error) {
	type plain ProviderOptions
	return fantasy.MarshalProviderType(TypeProviderOptions, plain(o))
}

// UnmarshalJSON implements custom JSON unmarshaling with type info.
func (o *ProviderOptions) UnmarshalJSON(data []byte) error {
	type plain ProviderOptions
	var p plain
	if err := fantasy.UnmarshalProviderType(data, &p); err != nil {
		return err
	}
	*o = ProviderOptions(p)
	return nil
}

// ReasoningData represents reasoning data for the OpenAI-compatible provider.
type ReasoningData struct {
	ReasoningContent string `json:"reasoning_content"`
	Reasoning        string `json:"reasoning"`
}

// GetReasoningContent returns the reasoning text from whichever field is
// populated.
func (r ReasoningData) GetReasoningContent() string {
	if r.ReasoningContent != "" {
		return r.ReasoningContent
	}
	return r.Reasoning
}

// ContentExtraFields injects non-standard JSON fields onto an individual
// message content block.
type ContentExtraFields struct {
	Fields map[string]any `json:"fields"`
}

// Options implements the ProviderOptions interface.
func (*ContentExtraFields) Options() {}

// MarshalJSON implements custom JSON marshaling with type info.
func (o ContentExtraFields) MarshalJSON() ([]byte, error) {
	type plain ContentExtraFields
	return fantasy.MarshalProviderType(TypeContentExtraFields, plain(o))
}

// UnmarshalJSON implements custom JSON unmarshaling with type info.
func (o *ContentExtraFields) UnmarshalJSON(data []byte) error {
	type plain ContentExtraFields
	var p plain
	if err := fantasy.UnmarshalProviderType(data, &p); err != nil {
		return err
	}
	*o = ContentExtraFields(p)
	return nil
}

// NewProviderOptions creates new provider options for the OpenAI-compatible
// provider.
func NewProviderOptions(opts *ProviderOptions) fantasy.ProviderOptions {
	return fantasy.ProviderOptions{
		Name: opts,
	}
}

// ParseOptions parses provider options from a map.
func ParseOptions(data map[string]any) (*ProviderOptions, error) {
	var options ProviderOptions
	if err := fantasy.ParseOptions(data, &options); err != nil {
		return nil, err
	}
	return &options, nil
}

func getContentExtraFields(providerOptions fantasy.ProviderOptions) map[string]any {
	if options, ok := providerOptions[Name]; ok {
		if options, ok := options.(*ContentExtraFields); ok {
			return options.Fields
		}
	}
	return nil
}

func hasContentExtraFields(partOpts, msgOpts fantasy.ProviderOptions) bool {
	return len(getContentExtraFields(partOpts)) > 0 || len(getContentExtraFields(msgOpts)) > 0
}
