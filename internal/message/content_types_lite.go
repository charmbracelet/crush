//go:build liteprovider

package message

import (
	liteanthropic "github.com/charmbracelet/crush/internal/agent/liteprovider/anthropic"
	liteopenai "github.com/charmbracelet/crush/internal/agent/liteprovider/openai"
)

type (
	responsesReasoningData = liteopenai.ResponsesReasoningMetadata
	anthropicReasoningData = liteanthropic.ReasoningOptionMetadata
)

const (
	openaiName    = liteopenai.Name
	anthropicName = liteanthropic.Name
)
