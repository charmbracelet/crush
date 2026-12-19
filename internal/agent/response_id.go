package agent

import (
	"charm.land/fantasy"
	"charm.land/fantasy/providers/openai"
	openaisdk "github.com/charmbracelet/openai-go"
)

// responseIDMetadataKey keys the entry the stream usage function records on
// the stream's metadata.
const responseIDMetadataKey = "crush.response_id"

// responseIDType is the type id responseIDMeta marshals under.
const responseIDType = "crush.response_id"

// responseIDMeta is the provider response id a model step received, carried
// on the stream's metadata so the traced step can record it.
type responseIDMeta struct {
	ResponseID string `json:"response_id"`
}

// Options implements [fantasy.ProviderOptionsData].
func (responseIDMeta) Options() {}

// MarshalJSON implements [json.Marshaler] with fantasy's type wrapper.
func (m responseIDMeta) MarshalJSON() ([]byte, error) {
	type plain responseIDMeta
	return fantasy.MarshalProviderType(responseIDType, plain(m))
}

// UnmarshalJSON implements [json.Unmarshaler] with fantasy's type wrapper.
func (m *responseIDMeta) UnmarshalJSON(data []byte) error {
	type plain responseIDMeta
	var p plain
	if err := fantasy.UnmarshalProviderType(data, &p); err != nil {
		return err
	}
	*m = responseIDMeta(p)
	return nil
}

func init() {
	fantasy.RegisterProviderType(responseIDType, func(data []byte) (fantasy.ProviderOptionsData, error) {
		var meta responseIDMeta
		if err := fantasy.UnmarshalProviderType(data, &meta); err != nil {
			return nil, err
		}
		return &meta, nil
	})
}

// responseIDStreamFunc wraps the provider's default stream usage handling and
// records the completion id every chunk carries, so the finish part's
// metadata names the provider response the step received and the step span
// can carry it as gen_ai.response.id for spend matching.
func responseIDStreamFunc(chunk openaisdk.ChatCompletionChunk, extra map[string]any, metadata fantasy.ProviderMetadata) (fantasy.Usage, fantasy.ProviderMetadata) {
	usage, metadata := openai.DefaultStreamUsageFunc(chunk, extra, metadata)
	if chunk.ID == "" {
		return usage, metadata
	}
	if metadata == nil {
		metadata = fantasy.ProviderMetadata{}
	}
	metadata[responseIDMetadataKey] = &responseIDMeta{ResponseID: chunk.ID}
	return usage, metadata
}

// responseIDFromMetadata reads the response id the stream usage function
// recorded.
func responseIDFromMetadata(metadata fantasy.ProviderMetadata) string {
	if meta, ok := metadata[responseIDMetadataKey].(*responseIDMeta); ok {
		return meta.ResponseID
	}
	return ""
}
