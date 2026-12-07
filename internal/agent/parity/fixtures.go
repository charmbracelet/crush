package parity

import (
	"net/http"

	"charm.land/fantasy"
)

// StreamCase is a named SSE fixture replayed through both provider stacks.
type StreamCase struct {
	Name string
	SSE  string
}

// ChatStreamCases returns the OpenAI Chat Completions fixtures shared by the
// capture (SDK) and compare (lite) tests.
//
// reasoning_content is intentionally excluded: the SDK's plain OpenAI chat
// provider ignores it, while the lite provider extracts it. That extraction
// is a superset of the SDK and is covered by the lite provider's own tests.
func ChatStreamCases() []StreamCase {
	return []StreamCase{
		{Name: "normal", SSE: chatNormalSSE},
		{Name: "tool_missing_finish", SSE: chatToolMissingFinishSSE},
		{Name: "truncated_tool", SSE: chatTruncatedToolSSE},
		{Name: "error_midstream", SSE: chatErrorSSE},
		{Name: "cached_usage", SSE: chatCachedUsageSSE},
		{Name: "zero_usage", SSE: chatZeroUsageAfterRealSSE},
	}
}

const chatNormalSSE = `data: {"id":"cmpl-1","choices":[{"index":0,"delta":{"role":"assistant","content":"Hello"}}]}

data: {"id":"cmpl-1","choices":[{"index":0,"delta":{"content":" world"},"finish_reason":null}]}

data: {"id":"cmpl-1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}

data: {"id":"cmpl-1","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":3,"total_tokens":13}}

data: [DONE]

`

const chatToolMissingFinishSSE = `data: {"id":"cmpl-3","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":"}}]}}]}

data: {"id":"cmpl-3","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"Paris\"}"}}]}}]}

data: [DONE]

`

const chatTruncatedToolSSE = `data: {"id":"cmpl-4","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_2","function":{"name":"get_weather","arguments":"{\"city\":\"Par"}}]}}]}

data: {"id":"cmpl-4","choices":[{"index":0,"delta":{},"finish_reason":"length"}]}

data: [DONE]

`

const chatErrorSSE = `data: {"id":"cmpl-5","choices":[{"index":0,"delta":{"content":"partial"}}]}

data: {"error":{"message":"boom","type":"server_error"}}

`

const chatCachedUsageSSE = `data: {"id":"cmpl-6","choices":[{"index":0,"delta":{"content":"ok"}}]}

data: {"id":"cmpl-6","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}

data: {"id":"cmpl-6","choices":[],"usage":{"prompt_tokens":100,"completion_tokens":10,"total_tokens":110,"prompt_tokens_details":{"cached_tokens":40},"completion_tokens_details":{"reasoning_tokens":4}}}

data: [DONE]

`

const chatZeroUsageAfterRealSSE = `data: {"id":"cmpl-7","choices":[{"index":0,"delta":{"content":"ok"}}],"usage":{"prompt_tokens":10,"completion_tokens":3,"total_tokens":13}}

data: {"id":"cmpl-7","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}

data: {"id":"cmpl-7","choices":[],"usage":{"prompt_tokens":0,"completion_tokens":0,"total_tokens":0}}

data: [DONE]

`

// ResponsesStreamCases returns the OpenAI Responses API fixtures shared by the
// capture (SDK) and compare (lite) tests.
func ResponsesStreamCases() []StreamCase {
	return []StreamCase{
		{Name: "normal", SSE: responsesNormalSSE},
		{Name: "reasoning", SSE: responsesReasoningSSE},
		{Name: "tool", SSE: responsesToolSSE},
		{Name: "truncated_tool", SSE: responsesTruncatedToolSSE},
		{Name: "error_midstream", SSE: responsesErrorSSE},
		{Name: "no_terminal", SSE: responsesNoTerminalSSE},
	}
}

const responsesNormalSSE = `event: response.created
data: {"type":"response.created","response":{"id":"resp_1","status":"in_progress"}}

event: response.output_item.added
data: {"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant"}}

event: response.output_text.delta
data: {"type":"response.output_text.delta","item_id":"msg_1","output_index":0,"delta":"Hello"}

event: response.output_text.delta
data: {"type":"response.output_text.delta","item_id":"msg_1","output_index":0,"delta":" world"}

event: response.output_item.done
data: {"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","content":[{"type":"output_text","text":"Hello world"}]}}

event: response.completed
data: {"type":"response.completed","response":{"id":"resp_1","status":"completed","usage":{"input_tokens":12,"output_tokens":4,"total_tokens":16,"input_tokens_details":{"cached_tokens":2},"output_tokens_details":{"reasoning_tokens":0}}}}

`

const responsesReasoningSSE = `event: response.created
data: {"type":"response.created","response":{"id":"resp_2","status":"in_progress"}}

event: response.output_item.added
data: {"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs_1","encrypted_content":"enc-abc","summary":[]}}

event: response.reasoning_summary_part.added
data: {"type":"response.reasoning_summary_part.added","item_id":"rs_1","output_index":0,"summary_index":0,"part":{"type":"summary_text","text":""}}

event: response.reasoning_summary_text.delta
data: {"type":"response.reasoning_summary_text.delta","item_id":"rs_1","output_index":0,"summary_index":0,"delta":"Think"}

event: response.output_item.done
data: {"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs_1","encrypted_content":"enc-abc","summary":[{"type":"summary_text","text":"Think"}]}}

event: response.output_item.added
data: {"type":"response.output_item.added","output_index":1,"item":{"type":"message","id":"msg_2","role":"assistant"}}

event: response.output_text.delta
data: {"type":"response.output_text.delta","item_id":"msg_2","output_index":1,"delta":"Done"}

event: response.output_item.done
data: {"type":"response.output_item.done","output_index":1,"item":{"type":"message","id":"msg_2","role":"assistant"}}

event: response.completed
data: {"type":"response.completed","response":{"id":"resp_2","status":"completed","usage":{"input_tokens":20,"output_tokens":6,"input_tokens_details":{"cached_tokens":5},"output_tokens_details":{"reasoning_tokens":2}}}}

`

const responsesToolSSE = `event: response.created
data: {"type":"response.created","response":{"id":"resp_3","status":"in_progress"}}

event: response.output_item.added
data: {"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"call_9","name":"get_weather"}}

event: response.function_call_arguments.delta
data: {"type":"response.function_call_arguments.delta","item_id":"fc_1","output_index":0,"delta":"{\"city\":"}

event: response.function_call_arguments.delta
data: {"type":"response.function_call_arguments.delta","item_id":"fc_1","output_index":0,"delta":"\"Paris\"}"}

event: response.output_item.done
data: {"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"call_9","name":"get_weather","arguments":"{\"city\":\"Paris\"}"}}

event: response.completed
data: {"type":"response.completed","response":{"id":"resp_3","status":"completed","usage":{"input_tokens":9,"output_tokens":5}}}

`

const responsesTruncatedToolSSE = `event: response.created
data: {"type":"response.created","response":{"id":"resp_4","status":"in_progress"}}

event: response.output_item.added
data: {"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_2","call_id":"call_10","name":"get_weather"}}

event: response.function_call_arguments.delta
data: {"type":"response.function_call_arguments.delta","item_id":"fc_2","output_index":0,"delta":"{\"city\":\"Par"}

event: response.output_item.done
data: {"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_2","call_id":"call_10","name":"get_weather","arguments":"{\"city\":\"Par"}}

event: response.completed
data: {"type":"response.completed","response":{"id":"resp_4","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"usage":{"input_tokens":9,"output_tokens":5}}}

`

const responsesErrorSSE = `event: response.created
data: {"type":"response.created","response":{"id":"resp_5","status":"in_progress"}}

event: response.output_item.added
data: {"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg_5","role":"assistant"}}

event: response.output_text.delta
data: {"type":"response.output_text.delta","item_id":"msg_5","output_index":0,"delta":"partial"}

event: error
data: {"type":"error","code":"server_error","message":"boom"}

`

const responsesNoTerminalSSE = `event: response.created
data: {"type":"response.created","response":{"id":"resp_6","status":"in_progress"}}

event: response.output_text.delta
data: {"type":"response.output_text.delta","item_id":"msg_6","output_index":0,"delta":"partial"}

`

// AnthropicStreamCases returns the Anthropic Messages API fixtures shared by
// the capture (SDK) and compare (lite) tests.
func AnthropicStreamCases() []StreamCase {
	return []StreamCase{
		{Name: "normal", SSE: anthropicNormalSSE},
		{Name: "tool_use", SSE: anthropicToolUseSSE},
		{Name: "thinking_signature", SSE: anthropicThinkingSSE},
		{Name: "redacted_thinking", SSE: anthropicRedactedSSE},
		{Name: "cache_usage", SSE: anthropicCacheUsageSSE},
		{Name: "error_midstream", SSE: anthropicErrorSSE},
	}
}

const anthropicNormalSSE = `event: message_start
data: {"type":"message_start","message":{"id":"msg_normal","type":"message","role":"assistant","model":"claude-test","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello"}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" world"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":5}}

event: message_stop
data: {"type":"message_stop"}

`

const anthropicToolUseSSE = `event: message_start
data: {"type":"message_start","message":{"id":"msg_tool","type":"message","role":"assistant","model":"claude-test","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":12,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"get_weather","input":{}}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"city\":"}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"\"Paris\"}"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":8}}

event: message_stop
data: {"type":"message_stop"}

`

const anthropicThinkingSSE = `event: message_start
data: {"type":"message_start","message":{"id":"msg_think","type":"message","role":"assistant","model":"claude-test","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":20,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Let me think"}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-abc"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: content_block_start
data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Answer"}}

event: content_block_stop
data: {"type":"content_block_stop","index":1}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":9}}

event: message_stop
data: {"type":"message_stop"}

`

const anthropicRedactedSSE = `event: message_start
data: {"type":"message_start","message":{"id":"msg_redacted","type":"message","role":"assistant","model":"claude-test","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":15,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"redacted_thinking","data":"redacted-blob"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: content_block_start
data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Done"}}

event: content_block_stop
data: {"type":"content_block_stop","index":1}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":3}}

event: message_stop
data: {"type":"message_stop"}

`

const anthropicCacheUsageSSE = `event: message_start
data: {"type":"message_start","message":{"id":"msg_cache","type":"message","role":"assistant","model":"claude-test","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":100,"cache_creation_input_tokens":40,"cache_read_input_tokens":60,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":7}}

event: message_stop
data: {"type":"message_stop"}

`

const anthropicErrorSSE = `event: message_start
data: {"type":"message_start","message":{"id":"msg_error","type":"message","role":"assistant","model":"claude-test","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":5,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Partial"}}

event: error
data: {"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}

`

// ResponseCase is a non-streaming JSON response fixture shared by the capture
// (SDK) and compare (lite) Generate tests.
type ResponseCase struct {
	Name string
	JSON string
}

// ChatGenerateCases returns the OpenAI Chat Completions non-streaming
// fixtures shared by the capture (SDK) and compare (lite) tests.
func ChatGenerateCases() []ResponseCase {
	return []ResponseCase{
		{Name: "text", JSON: chatGenerateTextJSON},
		{Name: "tool", JSON: chatGenerateToolJSON},
	}
}

const chatGenerateTextJSON = `{
  "id": "chatcmpl-gen-text",
  "object": "chat.completion",
  "model": "gpt-4o",
  "choices": [{
    "index": 0,
    "message": {"role": "assistant", "content": "Hello there"},
    "finish_reason": "stop"
  }],
  "usage": {
    "prompt_tokens": 11,
    "completion_tokens": 4,
    "total_tokens": 15,
    "prompt_tokens_details": {"cached_tokens": 3},
    "completion_tokens_details": {"reasoning_tokens": 2}
  }
}
`

const chatGenerateToolJSON = `{
  "id": "chatcmpl-gen-tool",
  "object": "chat.completion",
  "model": "gpt-4o",
  "choices": [{
    "index": 0,
    "message": {
      "role": "assistant",
      "content": null,
      "tool_calls": [{
        "id": "call_1",
        "type": "function",
        "function": {"name": "get_weather", "arguments": "{\"city\":\"Paris\"}"}
      }]
    },
    "finish_reason": "tool_calls"
  }],
  "usage": {"prompt_tokens": 9, "completion_tokens": 5, "total_tokens": 14}
}
`

// ResponsesGenerateCases returns the OpenAI Responses API non-streaming
// fixtures shared by the capture (SDK) and compare (lite) tests.
func ResponsesGenerateCases() []ResponseCase {
	return []ResponseCase{
		{Name: "text", JSON: responsesGenerateTextJSON},
		{Name: "reasoning_tool", JSON: responsesGenerateReasoningToolJSON},
	}
}

const responsesGenerateTextJSON = `{
  "id": "resp_gen_text",
  "object": "response",
  "status": "completed",
  "output": [{
    "type": "message",
    "id": "msg_gen",
    "role": "assistant",
    "content": [{"type": "output_text", "text": "Hello there"}]
  }],
  "usage": {
    "input_tokens": 12,
    "output_tokens": 4,
    "total_tokens": 16,
    "input_tokens_details": {"cached_tokens": 2},
    "output_tokens_details": {"reasoning_tokens": 0}
  }
}
`

const responsesGenerateReasoningToolJSON = `{
  "id": "resp_gen_tool",
  "object": "response",
  "status": "completed",
  "output": [
    {
      "type": "reasoning",
      "id": "rs_gen",
      "encrypted_content": "enc-gen",
      "summary": [{"type": "summary_text", "text": "Think"}]
    },
    {
      "type": "message",
      "id": "msg_gen2",
      "role": "assistant",
      "content": [{"type": "output_text", "text": "Done"}]
    },
    {
      "type": "function_call",
      "id": "fc_gen",
      "call_id": "call_gen",
      "name": "get_weather",
      "arguments": "{\"city\":\"Paris\"}"
    }
  ],
  "usage": {
    "input_tokens": 20,
    "output_tokens": 6,
    "total_tokens": 26,
    "input_tokens_details": {"cached_tokens": 5},
    "output_tokens_details": {"reasoning_tokens": 2}
  }
}
`

// AnthropicGenerateCases returns the Anthropic Messages API non-streaming
// fixtures shared by the capture (SDK) and compare (lite) tests.
func AnthropicGenerateCases() []ResponseCase {
	return []ResponseCase{
		{Name: "text", JSON: anthropicGenerateTextJSON},
		{Name: "thinking_tool", JSON: anthropicGenerateThinkingToolJSON},
	}
}

const anthropicGenerateTextJSON = `{
  "id": "msg_gen_text",
  "type": "message",
  "role": "assistant",
  "model": "claude-test",
  "content": [{"type": "text", "text": "Hello there"}],
  "stop_reason": "end_turn",
  "usage": {"input_tokens": 10, "output_tokens": 4}
}
`

const anthropicGenerateThinkingToolJSON = `{
  "id": "msg_gen",
  "type": "message",
  "role": "assistant",
  "model": "claude-test",
  "content": [
    {"type": "thinking", "thinking": "reasoning", "signature": "sig-gen"},
    {"type": "text", "text": "Hello"},
    {"type": "tool_use", "id": "toolu_gen", "name": "lookup", "input": {"q": "x"}}
  ],
  "stop_reason": "tool_use",
  "usage": {
    "input_tokens": 30,
    "output_tokens": 12,
    "cache_creation_input_tokens": 2,
    "cache_read_input_tokens": 3
  }
}
`

// ErrorCase is an HTTP error-response fixture shared by the capture (SDK) and
// compare (lite) Generate error tests.
type ErrorCase struct {
	Name   string
	Status int
	Body   string
}

// OpenAIErrorCases returns the OpenAI-shaped HTTP error fixtures shared by the
// chat and responses capture (SDK) and compare (lite) tests.
func OpenAIErrorCases() []ErrorCase {
	return []ErrorCase{
		{
			Name:   "bad_request",
			Status: http.StatusBadRequest,
			Body:   `{"error":{"message":"bad request","type":"invalid_request_error","code":"bad_request"}}`,
		},
		{
			Name:   "unauthorized",
			Status: http.StatusUnauthorized,
			Body:   `{"error":{"message":"invalid api key","type":"invalid_request_error","code":"invalid_api_key"}}`,
		},
		{
			Name:   "rate_limit",
			Status: http.StatusTooManyRequests,
			Body:   `{"error":{"message":"rate limited","type":"rate_limit_error","code":"rate_limit_exceeded"}}`,
		},
		{
			Name:   "server_error",
			Status: http.StatusInternalServerError,
			Body:   `{"error":{"message":"server exploded","type":"server_error","code":"internal_error"}}`,
		},
		{
			Name:   "non_json",
			Status: http.StatusInternalServerError,
			Body:   "upstream unavailable",
		},
	}
}

// AnthropicErrorCases returns the Anthropic-shaped HTTP error fixtures shared
// by the capture (SDK) and compare (lite) tests.
func AnthropicErrorCases() []ErrorCase {
	return []ErrorCase{
		{
			Name:   "bad_request",
			Status: http.StatusBadRequest,
			Body:   `{"type":"error","error":{"type":"invalid_request_error","message":"bad request"}}`,
		},
		{
			Name:   "unauthorized",
			Status: http.StatusUnauthorized,
			Body:   `{"type":"error","error":{"type":"authentication_error","message":"invalid api key"}}`,
		},
		{
			Name:   "rate_limit",
			Status: http.StatusTooManyRequests,
			Body:   `{"type":"error","error":{"type":"rate_limit_error","message":"rate limited"}}`,
		},
		{
			Name:   "server_error",
			Status: http.StatusInternalServerError,
			Body:   `{"type":"error","error":{"type":"api_error","message":"server exploded"}}`,
		},
		{
			Name:   "non_json",
			Status: http.StatusInternalServerError,
			Body:   "upstream unavailable",
		},
	}
}

// ObjectSchemaName is the schema name shared by the object parity fixtures.
// It also names the forced tool in tool-mode fixtures.
const ObjectSchemaName = "record"

// ObjectSchema is the structured-output schema shared by the object parity
// fixtures.
func ObjectSchema() fantasy.Schema {
	return fantasy.Schema{
		Type: "object",
		Properties: map[string]*fantasy.Schema{
			"name":  {Type: "string"},
			"count": {Type: "number"},
		},
		Required: []string{"name", "count"},
	}
}

// ObjectCase is a named structured-output fixture shared by the capture (SDK)
// and compare (lite) object-mode tests. JSON is the non-streaming response body
// and SSE is the streaming response body for the same logical object.
type ObjectCase struct {
	Name string
	Mode fantasy.ObjectMode
	JSON string
	SSE  string
}

// ChatObjectCases returns the Chat Completions structured-output fixtures per
// object mode.
func ChatObjectCases() []ObjectCase {
	return []ObjectCase{
		{Name: "text", Mode: fantasy.ObjectModeText, JSON: chatObjectTextJSON, SSE: chatObjectTextSSE},
		{Name: "tool", Mode: fantasy.ObjectModeTool, JSON: chatObjectToolJSON, SSE: chatObjectToolSSE},
		{Name: "json", Mode: fantasy.ObjectModeJSON, JSON: chatObjectTextJSON, SSE: chatObjectTextSSE},
	}
}

// ResponsesObjectCases returns the Responses API structured-output fixtures per
// object mode.
func ResponsesObjectCases() []ObjectCase {
	return []ObjectCase{
		{Name: "text", Mode: fantasy.ObjectModeText, JSON: responsesObjectTextJSON, SSE: responsesObjectTextSSE},
		{Name: "tool", Mode: fantasy.ObjectModeTool, JSON: responsesObjectToolJSON, SSE: responsesObjectToolSSE},
		{Name: "json", Mode: fantasy.ObjectModeJSON, JSON: responsesObjectTextJSON, SSE: responsesObjectTextSSE},
	}
}

// AnthropicObjectCases returns the Anthropic Messages structured-output
// fixtures per object mode.
func AnthropicObjectCases() []ObjectCase {
	return []ObjectCase{
		{Name: "text", Mode: fantasy.ObjectModeText, JSON: anthropicObjectTextJSON, SSE: anthropicObjectTextSSE},
		{Name: "tool", Mode: fantasy.ObjectModeTool, JSON: anthropicObjectToolJSON, SSE: anthropicObjectToolSSE},
	}
}

const chatObjectTextJSON = `{
  "id": "chatcmpl_obj",
  "object": "chat.completion",
  "choices": [
    {
      "index": 0,
      "message": {
        "role": "assistant",
        "content": "{\"name\":\"widget\",\"count\":2}"
      },
      "finish_reason": "stop"
    }
  ],
  "usage": {"prompt_tokens": 10, "completion_tokens": 8, "total_tokens": 18}
}
`

const chatObjectTextSSE = `data: {"id":"chatcmpl_obj","choices":[{"index":0,"delta":{"role":"assistant","content":"{\"name\":"}}]}

data: {"id":"chatcmpl_obj","choices":[{"index":0,"delta":{"content":"\"widget\",\"count\":2}"}}]}

data: {"id":"chatcmpl_obj","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}

data: {"id":"chatcmpl_obj","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":8,"total_tokens":18}}

data: [DONE]

`

const chatObjectToolJSON = `{
  "id": "chatcmpl_tool",
  "object": "chat.completion",
  "choices": [
    {
      "index": 0,
      "message": {
        "role": "assistant",
        "content": null,
        "tool_calls": [
          {
            "id": "call_obj",
            "type": "function",
            "function": {
              "name": "record",
              "arguments": "{\"name\":\"widget\",\"count\":2}"
            }
          }
        ]
      },
      "finish_reason": "tool_calls"
    }
  ],
  "usage": {"prompt_tokens": 10, "completion_tokens": 8, "total_tokens": 18}
}
`

const chatObjectToolSSE = `data: {"id":"chatcmpl_tool","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_obj","type":"function","function":{"name":"record","arguments":"{\"name\":"}}]}}]}

data: {"id":"chatcmpl_tool","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"widget\",\"count\":2}"}}]}}]}

data: {"id":"chatcmpl_tool","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}

data: {"id":"chatcmpl_tool","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":8,"total_tokens":18}}

data: [DONE]

`

const responsesObjectTextJSON = `{
  "id": "resp_obj",
  "object": "response",
  "status": "completed",
  "output": [
    {
      "type": "message",
      "id": "msg_obj",
      "role": "assistant",
      "content": [
        {"type": "output_text", "text": "{\"name\":\"widget\",\"count\":2}"}
      ]
    }
  ],
  "usage": {"input_tokens": 12, "output_tokens": 8, "total_tokens": 20}
}
`

const responsesObjectTextSSE = `event: response.created
data: {"type":"response.created","response":{"id":"resp_obj","status":"in_progress"}}

event: response.output_item.added
data: {"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg_obj","role":"assistant"}}

event: response.output_text.delta
data: {"type":"response.output_text.delta","item_id":"msg_obj","output_index":0,"delta":"{\"name\":"}

event: response.output_text.delta
data: {"type":"response.output_text.delta","item_id":"msg_obj","output_index":0,"delta":"\"widget\",\"count\":2}"}

event: response.output_item.done
data: {"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"msg_obj","role":"assistant","content":[{"type":"output_text","text":"{\"name\":\"widget\",\"count\":2}"}]}}

event: response.completed
data: {"type":"response.completed","response":{"id":"resp_obj","status":"completed","usage":{"input_tokens":12,"output_tokens":8,"total_tokens":20}}}

`

const responsesObjectToolJSON = `{
  "id": "resp_tool",
  "object": "response",
  "status": "completed",
  "output": [
    {
      "type": "function_call",
      "id": "fc_obj",
      "call_id": "call_obj",
      "name": "record",
      "arguments": "{\"name\":\"widget\",\"count\":2}"
    }
  ],
  "usage": {"input_tokens": 12, "output_tokens": 8, "total_tokens": 20}
}
`

const responsesObjectToolSSE = `event: response.created
data: {"type":"response.created","response":{"id":"resp_tool","status":"in_progress"}}

event: response.output_item.added
data: {"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_obj","call_id":"call_obj","name":"record"}}

event: response.function_call_arguments.delta
data: {"type":"response.function_call_arguments.delta","item_id":"fc_obj","output_index":0,"delta":"{\"name\":"}

event: response.function_call_arguments.delta
data: {"type":"response.function_call_arguments.delta","item_id":"fc_obj","output_index":0,"delta":"\"widget\",\"count\":2}"}

event: response.output_item.done
data: {"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_obj","call_id":"call_obj","name":"record","arguments":"{\"name\":\"widget\",\"count\":2}"}}

event: response.completed
data: {"type":"response.completed","response":{"id":"resp_tool","status":"completed","usage":{"input_tokens":12,"output_tokens":8,"total_tokens":20}}}

`

const anthropicObjectTextJSON = `{
  "id": "msg_obj",
  "type": "message",
  "role": "assistant",
  "model": "claude-test",
  "content": [
    {"type": "text", "text": "{\"name\":\"widget\",\"count\":2}"}
  ],
  "stop_reason": "end_turn",
  "usage": {"input_tokens": 10, "output_tokens": 8}
}
`

const anthropicObjectTextSSE = `event: message_start
data: {"type":"message_start","message":{"id":"msg_obj","type":"message","role":"assistant","model":"claude-test","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"{\"name\":"}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"\"widget\",\"count\":2}"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":8}}

event: message_stop
data: {"type":"message_stop"}

`

const anthropicObjectToolJSON = `{
  "id": "msg_tool",
  "type": "message",
  "role": "assistant",
  "model": "claude-test",
  "content": [
    {"type": "tool_use", "id": "toolu_obj", "name": "record", "input": {"name": "widget", "count": 2}}
  ],
  "stop_reason": "tool_use",
  "usage": {"input_tokens": 10, "output_tokens": 8}
}
`

const anthropicObjectToolSSE = `event: message_start
data: {"type":"message_start","message":{"id":"msg_tool","type":"message","role":"assistant","model":"claude-test","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_obj","name":"record","input":{}}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"name\":"}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"\"widget\",\"count\":2}"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":8}}

event: message_stop
data: {"type":"message_stop"}

`
