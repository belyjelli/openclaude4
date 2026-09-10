package session

import (
	"github.com/gitlawb/openclaude4/internal/apialign"
	sdk "github.com/sashabaranov/go-openai"
)

const recoveryToolResultText = "[session recovery] Tool run was interrupted or incomplete before a result was saved."

// RepairTranscript ensures every assistant message with tool calls has matching tool-role
// messages for each tool_call_id. Missing results are appended so the transcript is valid
// for the chat API after an interrupted save or crash mid-tool round.
func RepairTranscript(msgs []sdk.ChatCompletionMessage) []sdk.ChatCompletionMessage {
	return apialign.SealDanglingToolCalls(msgs, recoveryToolResultText)
}
