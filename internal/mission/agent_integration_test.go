package mission

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gitlawb/openclaude4/internal/chatstream"
	"github.com/gitlawb/openclaude4/internal/core"
	"github.com/gitlawb/openclaude4/internal/skills"
	"github.com/gitlawb/openclaude4/internal/tools"
	sdk "github.com/sashabaranov/go-openai"
)

// emptyRegistry gives the agent a tool set it will not use: these tests drive
// the loop, not the tools.
func emptyRegistry(t *testing.T) *tools.Registry {
	t.Helper()
	return tools.NewDefaultRegistry(skills.EmptyCatalog())
}

// fakeStream serves scripted assistant turns without any HTTP at all. It exists
// because chatstream.Stream replaced the concrete *sdk.ChatCompletionStream:
// before that change a fake like this was impossible to write, and the loop
// could only be tested against a live model.
type fakeStream struct {
	chunks []sdk.ChatCompletionStreamResponse
	i      int
	closed bool
}

func (f *fakeStream) Recv() (sdk.ChatCompletionStreamResponse, error) {
	if f.i >= len(f.chunks) {
		return sdk.ChatCompletionStreamResponse{}, io.EOF
	}
	c := f.chunks[f.i]
	f.i++
	return c, nil
}

func (f *fakeStream) Close() error { f.closed = true; return nil }

// fakeClient answers work turns and verification calls from scripts.
type fakeClient struct {
	mu sync.Mutex
	// workReplies are the assistant messages for tool-less work turns.
	workReplies []string
	// verdicts are the JSON bodies returned to the verifier.
	verdicts []Verdict
	work     int
	verify   int
	failNext error
}

func textChunk(s string) sdk.ChatCompletionStreamResponse {
	return sdk.ChatCompletionStreamResponse{
		Choices: []sdk.ChatCompletionStreamChoice{{
			Delta:        sdk.ChatCompletionStreamChoiceDelta{Content: s},
			FinishReason: sdk.FinishReasonStop,
		}},
	}
}

func (c *fakeClient) StreamChatWithTools(_ context.Context, msgs []sdk.ChatCompletionMessage, tools []sdk.Tool) (chatstream.Stream, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.failNext; err != nil {
		c.failNext = nil
		return nil, err
	}
	// The verifier is the only caller that sends no tools and a system prompt
	// about verifying.
	isVerify := len(tools) == 0 && len(msgs) > 0 &&
		msgs[0].Role == sdk.ChatMessageRoleSystem && strings.Contains(msgs[0].Content, "verifying")
	if isVerify {
		v := Verdict{}
		if c.verify < len(c.verdicts) {
			v = c.verdicts[c.verify]
		} else if len(c.verdicts) > 0 {
			v = c.verdicts[len(c.verdicts)-1]
		}
		c.verify++
		b, _ := json.Marshal(v)
		return &fakeStream{chunks: []sdk.ChatCompletionStreamResponse{textChunk(string(b))}}, nil
	}
	reply := "did some work"
	if c.work < len(c.workReplies) {
		reply = c.workReplies[c.work]
	} else if len(c.workReplies) > 0 {
		reply = c.workReplies[len(c.workReplies)-1]
	}
	c.work++
	return &fakeStream{chunks: []sdk.ChatCompletionStreamResponse{textChunk(reply)}}, nil
}

// The whole stack: a real core.Agent doing turns, a real AgentVerifier reading
// the model's JSON, and the loop deciding when to stop.
func TestMissionWithRealAgent(t *testing.T) {
	client := &fakeClient{
		workReplies: []string{"wrote the failing test", "made it pass"},
		verdicts: []Verdict{
			{Progress: true, Next: "now make the test pass"},
			{Done: true, Progress: true, Reason: "suite is green"},
		},
	}
	var messages []sdk.ChatCompletionMessage
	agent := &core.Agent{
		Client:            client,
		Registry:          emptyRegistry(t),
		CheckpointOnError: true,
	}
	store := &Store{Dir: t.TempDir()}
	r := &Runner{
		Worker:   &AgentWorker{Agent: agent, Messages: &messages},
		Verifier: &AgentVerifier{Client: client},
		Store:    store,
		Sleep:    func(context.Context, time.Duration) error { return nil },
	}
	m, err := New("integration", "make the tests pass", "go test ./... exits zero", Budget{MaxSteps: 10})
	if err != nil {
		t.Fatal(err)
	}

	if err := r.Run(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if m.Status != StatusDone {
		t.Fatalf("status = %s (%s)", m.Status, m.Note)
	}
	if m.Spend.Steps != 2 {
		t.Fatalf("steps = %d, want 2", m.Spend.Steps)
	}
	if m.Steps[0].Summary != "wrote the failing test" {
		t.Errorf("step 1 summary = %q", m.Steps[0].Summary)
	}
	if client.verify != 2 {
		t.Errorf("verifier called %d times, want once per step", client.verify)
	}
	// Verification must not pollute the working transcript.
	for _, msg := range messages {
		if strings.Contains(msg.Content, "verifying") {
			t.Fatal("the verifier's system prompt leaked into the work transcript")
		}
	}
	saved, err := store.Load("integration")
	if err != nil {
		t.Fatal(err)
	}
	if saved.Status != StatusDone {
		t.Fatalf("persisted status = %s", saved.Status)
	}
}

// A stream failure must cost a retry, not the run — and with CheckpointOnError
// the transcript keeps what was already done.
func TestMissionSurvivesStreamError(t *testing.T) {
	client := &fakeClient{
		workReplies: []string{"recovered and finished"},
		verdicts:    []Verdict{{Done: true, Progress: true, Reason: "ok"}},
		failNext:    fmt.Errorf("connection reset by peer"),
	}
	var messages []sdk.ChatCompletionMessage
	agent := &core.Agent{Client: client, Registry: emptyRegistry(t), CheckpointOnError: true}
	r := &Runner{
		Worker:   &AgentWorker{Agent: agent, Messages: &messages},
		Verifier: &AgentVerifier{Client: client},
		Store:    &Store{Dir: t.TempDir()},
		Sleep:    func(context.Context, time.Duration) error { return nil },
	}
	m, _ := New("resilient", "finish the job", "it is finished", Budget{MaxSteps: 5})

	if err := r.Run(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if m.Status != StatusDone {
		t.Fatalf("status = %s (%s); a transient stream error should not end a mission", m.Status, m.Note)
	}
	if m.Steps[0].Attempts != 2 {
		t.Errorf("attempts = %d, want the failure retried", m.Steps[0].Attempts)
	}
}

// A verifier that will not answer in JSON must not be read as "done".
func TestMissionRejectsUnparseableVerdict(t *testing.T) {
	client := &fakeClient{workReplies: []string{"did a thing"}}
	// No verdicts scripted, so the verifier returns "{}" — parseable, not done.
	// Override with prose to exercise the failure path.
	client.verdicts = nil
	prose := &proseVerifierClient{fakeClient: client}

	var messages []sdk.ChatCompletionMessage
	agent := &core.Agent{Client: client, Registry: emptyRegistry(t), CheckpointOnError: true}
	r := &Runner{
		Worker:        &AgentWorker{Agent: agent, Messages: &messages},
		Verifier:      &AgentVerifier{Client: prose},
		Store:         &Store{Dir: t.TempDir()},
		Sleep:         func(context.Context, time.Duration) error { return nil },
		MaxNoProgress: 2,
	}
	m, _ := New("prose", "do it", "it is done", Budget{MaxSteps: 10})

	if err := r.Run(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if m.Status == StatusDone {
		t.Fatal("an unreadable verdict must never be treated as completion")
	}
	if m.Status != StatusHalted {
		t.Fatalf("status = %s, want halted", m.Status)
	}
}

// proseVerifierClient answers verification calls with prose instead of JSON.
type proseVerifierClient struct{ *fakeClient }

func (c *proseVerifierClient) StreamChatWithTools(ctx context.Context, msgs []sdk.ChatCompletionMessage, tools []sdk.Tool) (chatstream.Stream, error) {
	if len(tools) == 0 && len(msgs) > 0 && strings.Contains(msgs[0].Content, "verifying") {
		return &fakeStream{chunks: []sdk.ChatCompletionStreamResponse{
			textChunk("Yes, I'm confident this is all finished!"),
		}}, nil
	}
	return c.fakeClient.StreamChatWithTools(ctx, msgs, tools)
}
