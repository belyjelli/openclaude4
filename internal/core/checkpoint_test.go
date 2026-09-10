package core

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/gitlawb/openclaude4/internal/chatstream"
	"github.com/gitlawb/openclaude4/internal/skills"
	"github.com/gitlawb/openclaude4/internal/tools"
	sdk "github.com/sashabaranov/go-openai"
)

// scriptStream replays canned stream responses.
type scriptStream struct {
	chunks []sdk.ChatCompletionStreamResponse
	i      int
}

func (s *scriptStream) Recv() (sdk.ChatCompletionStreamResponse, error) {
	if s.i >= len(s.chunks) {
		return sdk.ChatCompletionStreamResponse{}, io.EOF
	}
	c := s.chunks[s.i]
	s.i++
	return c, nil
}

func (s *scriptStream) Close() error { return nil }

// toolCallThenFail answers the first request with an assistant turn that calls a
// tool, then fails every later request — the shape of a stream dying mid-turn
// after tools have already run.
type toolCallThenFail struct {
	calls int
	tool  string
}

func (c *toolCallThenFail) StreamChatWithTools(context.Context, []sdk.ChatCompletionMessage, []sdk.Tool) (chatstream.Stream, error) {
	c.calls++
	if c.calls > 1 {
		return nil, errors.New("connection reset by peer")
	}
	return &scriptStream{chunks: []sdk.ChatCompletionStreamResponse{{
		Choices: []sdk.ChatCompletionStreamChoice{{
			Delta: sdk.ChatCompletionStreamChoiceDelta{
				Content: "reading the file now",
				ToolCalls: []sdk.ToolCall{{
					Index:    intPtr(0),
					ID:       "call_1",
					Type:     sdk.ToolTypeFunction,
					Function: sdk.FunctionCall{Name: c.tool, Arguments: `{"file_path":"x.txt"}`},
				}},
			},
			FinishReason: sdk.FinishReasonToolCalls,
		}},
	}}}, nil
}

func intPtr(i int) *int { return &i }

func checkpointAgent(t *testing.T, checkpoint bool, client StreamClient) *Agent {
	t.Helper()
	return &Agent{
		Client:            client,
		Registry:          tools.NewDefaultRegistry(skills.EmptyCatalog()),
		Out:               io.Discard,
		CheckpointOnError: checkpoint,
	}
}

// Without checkpointing the failed turn is discarded — the historical behaviour,
// and the reason hours of work could vanish on a transient error.
func TestUnwindTurn_DiscardsByDefault(t *testing.T) {
	client := &toolCallThenFail{tool: "FileRead"}
	agent := checkpointAgent(t, false, client)
	messages := []sdk.ChatCompletionMessage{{Role: sdk.ChatMessageRoleSystem, Content: "sys"}}
	before := len(messages)

	err := agent.RunUserTurn(context.Background(), &messages, "do the thing")
	if err == nil {
		t.Fatal("expected the stream error to surface")
	}
	if len(messages) != before {
		t.Fatalf("transcript has %d messages, want the turn discarded back to %d", len(messages), before)
	}
}

// With checkpointing the work stays, and the transcript is still valid to send.
func TestUnwindTurn_CheckpointKeepsAndSealsTurn(t *testing.T) {
	client := &toolCallThenFail{tool: "FileRead"}
	agent := checkpointAgent(t, true, client)
	messages := []sdk.ChatCompletionMessage{{Role: sdk.ChatMessageRoleSystem, Content: "sys"}}

	err := agent.RunUserTurn(context.Background(), &messages, "do the thing")
	if err == nil {
		t.Fatal("expected the stream error to surface")
	}

	// The user message and the assistant's work must survive.
	var sawUser, sawAssistant bool
	for _, m := range messages {
		if m.Role == sdk.ChatMessageRoleUser && strings.Contains(m.Content, "do the thing") {
			sawUser = true
		}
		if m.Role == sdk.ChatMessageRoleAssistant && len(m.ToolCalls) > 0 {
			sawAssistant = true
		}
	}
	if !sawUser {
		t.Error("the user message was discarded despite CheckpointOnError")
	}
	if !sawAssistant {
		t.Error("the assistant turn was discarded despite CheckpointOnError")
	}

	// And the invariant that made discarding tempting must hold: every
	// tool_call needs a matching tool result, or the next request is rejected.
	assertNoDanglingToolCalls(t, messages)
}

// The iteration cap takes the same path.
func TestUnwindTurn_CheckpointAtIterationLimit(t *testing.T) {
	// A client that always asks for a tool never lets the turn finish.
	client := &alwaysToolCall{}
	agent := checkpointAgent(t, true, client)
	agent.MaxIterations = 2
	messages := []sdk.ChatCompletionMessage{{Role: sdk.ChatMessageRoleSystem, Content: "sys"}}

	err := agent.RunUserTurn(context.Background(), &messages, "loop forever")
	var limitErr *IterationLimitError
	if !errors.As(err, &limitErr) {
		t.Fatalf("err = %v, want IterationLimitError", err)
	}
	if len(messages) <= 1 {
		t.Fatal("the turn was discarded at the iteration cap despite CheckpointOnError")
	}
	assertNoDanglingToolCalls(t, messages)
}

type alwaysToolCall struct{}

func (alwaysToolCall) StreamChatWithTools(context.Context, []sdk.ChatCompletionMessage, []sdk.Tool) (chatstream.Stream, error) {
	return &scriptStream{chunks: []sdk.ChatCompletionStreamResponse{{
		Choices: []sdk.ChatCompletionStreamChoice{{
			Delta: sdk.ChatCompletionStreamChoiceDelta{
				ToolCalls: []sdk.ToolCall{{
					Index:    intPtr(0),
					ID:       "call_loop",
					Type:     sdk.ToolTypeFunction,
					Function: sdk.FunctionCall{Name: "FileRead", Arguments: `{"file_path":"x.txt"}`},
				}},
			},
			FinishReason: sdk.FinishReasonToolCalls,
		}},
	}}}, nil
}

// assertNoDanglingToolCalls checks the invariant the chat APIs enforce: every
// assistant tool_call is followed by a tool message carrying its id.
func assertNoDanglingToolCalls(t *testing.T, msgs []sdk.ChatCompletionMessage) {
	t.Helper()
	results := make(map[string]bool)
	for _, m := range msgs {
		if m.Role == sdk.ChatMessageRoleTool && m.ToolCallID != "" {
			results[m.ToolCallID] = true
		}
	}
	for _, m := range msgs {
		if m.Role != sdk.ChatMessageRoleAssistant {
			continue
		}
		for _, tc := range m.ToolCalls {
			if tc.ID != "" && !results[tc.ID] {
				t.Fatalf("tool_call %q has no result; this transcript would be rejected by the API", tc.ID)
			}
		}
	}
}
