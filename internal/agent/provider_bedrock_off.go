//go:build nobedrock

package agent

import (
	"errors"

	"charm.land/fantasy"
)

// bedrockProviderName is kept for routing and string comparisons even when
// Bedrock support is excluded at build time.
const bedrockProviderName = "bedrock"

func (c *coordinator) buildBedrockProvider(string, map[string]string, string) (fantasy.Provider, error) {
	return nil, errors.New("bedrock provider disabled at build time (rebuild without -tags nobedrock)")
}
