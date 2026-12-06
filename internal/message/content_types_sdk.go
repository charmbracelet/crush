//go:build !liteprovider

package message

import (
	sdkanthropic "charm.land/fantasy/providers/anthropic"
	sdkopenai "charm.land/fantasy/providers/openai"
)

type (
	responsesReasoningData = sdkopenai.ResponsesReasoningMetadata
	anthropicReasoningData = sdkanthropic.ReasoningOptionMetadata
)

const (
	openaiName    = sdkopenai.Name
	anthropicName = sdkanthropic.Name
)
