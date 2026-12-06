//go:build liteprovider

package openai

const chatNormalSSE = `data: {"id":"cmpl-1","choices":[{"index":0,"delta":{"role":"assistant","content":"Hello"}}]}

data: {"id":"cmpl-1","choices":[{"index":0,"delta":{"content":" world"},"finish_reason":null}]}

data: {"id":"cmpl-1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}

data: {"id":"cmpl-1","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":3,"total_tokens":13}}

data: [DONE]

`

const chatReasoningSSE = `data: {"id":"cmpl-2","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"Let me think"}}]}

data: {"id":"cmpl-2","choices":[{"index":0,"delta":{"content":"Answer"}}]}

data: {"id":"cmpl-2","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}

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
