// Package chatstream defines the streaming-turn seam between the kernel and a
// model backend.
//
// It exists because *sdk.ChatCompletionStream cannot be constructed outside
// go-openai: it embeds an unexported streamReader holding an *http.Response.
// Returning that concrete type from the provider interface therefore limited
// backends to OpenAI-compatible HTTP endpoints. Recv and Close are the only
// methods the kernel uses, so naming them here lets a subprocess, a local
// runtime, or a recorded fixture serve a turn just as well.
package chatstream

import sdk "github.com/sashabaranov/go-openai"

// Stream yields one streaming assistant turn. Recv returns io.EOF when the turn
// is complete. Callers must Close it exactly once.
//
// *sdk.ChatCompletionStream satisfies this interface as-is.
type Stream interface {
	Recv() (sdk.ChatCompletionStreamResponse, error)
	Close() error
}
