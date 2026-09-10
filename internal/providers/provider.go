package providers

import (
	"context"

	"github.com/gitlawb/openclaude4/internal/chatstream"
	sdk "github.com/sashabaranov/go-openai"
)

// ChatStreamer streams assistant text without tools (optional transports / tests).
type ChatStreamer interface {
	StreamChat(ctx context.Context, messages []sdk.ChatCompletionMessage) (chatstream.Stream, error)
}
