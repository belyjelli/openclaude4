package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	sdk "github.com/sashabaranov/go-openai"
)

const sideQuestionSystem = `You are a concise assistant. Answer the user's question directly in plain text.
Do not suggest running shell commands or using external tools unless the user explicitly asks.`

// SideQuestion runs a single non-tool completion (does not modify the main session transcript).
func SideQuestion(ctx context.Context, client StreamClient, question string) (string, error) {
	q := strings.TrimSpace(question)
	if q == "" {
		return "", errors.New("usage: /btw <your question>")
	}
	return SideChat(ctx, client, sideQuestionSystem, q)
}

// SideChat runs one non-tool completion with the given system and user prompts,
// leaving the main transcript untouched. Callers that need a judgement about a
// conversation rather than a continuation of it use this, so the question is
// asked with a clean context and costs a fraction of a full turn.
func SideChat(ctx context.Context, client StreamClient, system, user string) (string, error) {
	if client == nil {
		return "", errors.New("side chat: no client")
	}
	if strings.TrimSpace(user) == "" {
		return "", errors.New("side chat: empty prompt")
	}
	var msgs []sdk.ChatCompletionMessage
	if strings.TrimSpace(system) != "" {
		msgs = append(msgs, sdk.ChatCompletionMessage{Role: sdk.ChatMessageRoleSystem, Content: system})
	}
	msgs = append(msgs, sdk.ChatCompletionMessage{Role: sdk.ChatMessageRoleUser, Content: user})

	stream, err := client.StreamChatWithTools(ctx, msgs, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = stream.Close() }()

	assistant, err := consumeAssistantStream(stream, io.Discard, nil, 1, streamClientModel(client))
	if err != nil {
		return "", err
	}
	if len(assistant.ToolCalls) > 0 {
		return strings.TrimSpace(assistant.Content),
			fmt.Errorf("model requested tools in a side question (try rephrasing; content above may be partial)")
	}
	return strings.TrimSpace(assistant.Content), nil
}
