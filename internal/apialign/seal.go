package apialign

import sdk "github.com/sashabaranov/go-openai"

// SealDanglingToolCalls appends a synthetic tool result for every assistant
// tool_call that has no matching tool message, and returns the repaired slice.
//
// A transcript holding an assistant message with tool_calls but no results for
// them is rejected by the chat APIs. That is why an interrupted turn cannot
// simply be left as-is — and, historically, why it was discarded instead.
// Sealing keeps the work while restoring the invariant.
//
// reason is the content given to each synthetic result; it is what the model
// reads when the conversation continues, so it should say what happened.
func SealDanglingToolCalls(msgs []sdk.ChatCompletionMessage, reason string) []sdk.ChatCompletionMessage {
	if len(msgs) == 0 {
		return msgs
	}
	if reason == "" {
		reason = "Tool run was interrupted before a result was recorded."
	}
	out := append([]sdk.ChatCompletionMessage(nil), msgs...)
	for i := 0; i < len(out); {
		if out[i].Role != sdk.ChatMessageRoleAssistant || len(out[i].ToolCalls) == 0 {
			i++
			continue
		}
		end := i + 1
		seen := make(map[string]struct{})
		for end < len(out) && out[end].Role == sdk.ChatMessageRoleTool {
			if out[end].ToolCallID != "" {
				seen[out[end].ToolCallID] = struct{}{}
			}
			end++
		}
		var insert []sdk.ChatCompletionMessage
		for _, tc := range out[i].ToolCalls {
			if tc.ID == "" {
				continue
			}
			if _, ok := seen[tc.ID]; ok {
				continue
			}
			insert = append(insert, sdk.ChatCompletionMessage{
				Role:       sdk.ChatMessageRoleTool,
				Name:       tc.Function.Name,
				ToolCallID: tc.ID,
				Content:    reason,
			})
		}
		if len(insert) == 0 {
			i = end
			continue
		}
		out = append(out[:end], append(insert, out[end:]...)...)
		i = end + len(insert)
	}
	Transcript(out)
	return out
}
