package mission

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gitlawb/openclaude4/internal/core"
	sdk "github.com/sashabaranov/go-openai"
)

// Worker performs one increment of the mission and returns what it did.
type Worker interface {
	Work(ctx context.Context, instruction string) (summary string, err error)
}

// Verifier judges a step against the mission's completion test.
type Verifier interface {
	Verify(ctx context.Context, m *Mission, lastSummary string) (Verdict, error)
}

// Runner drives a mission to a terminal status.
type Runner struct {
	Worker   Worker
	Verifier Verifier
	Store    *Store

	// OnStep is called after each recorded step, for progress output.
	OnStep func(m *Mission, s Step)
	// MaxAttempts is how many times one step is retried after a transient
	// failure. Zero means DefaultMaxAttempts.
	MaxAttempts int
	// MaxConsecutiveErrors halts after this many steps fail in a row. Zero means
	// DefaultMaxConsecutiveErrors.
	MaxConsecutiveErrors int
	// MaxNoProgress halts after this many steps in a row make no progress. Zero
	// means DefaultMaxNoProgress. This is the rule that catches an agent looping
	// confidently on something it cannot do.
	MaxNoProgress int
	// ProgressWindow is how many recent steps go into the next instruction.
	ProgressWindow int

	// Now and Sleep are injectable so tests do not wait out real backoff.
	Now   func() time.Time
	Sleep func(ctx context.Context, d time.Duration) error
}

// Defaults for [Runner].
const (
	DefaultMaxAttempts          = 3
	DefaultMaxConsecutiveErrors = 3
	DefaultMaxNoProgress        = 3
	DefaultProgressWindow       = 12
	retryBaseDelay              = 2 * time.Second
	retryMaxDelay               = 60 * time.Second
)

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now().UTC()
}

func (r *Runner) sleep(ctx context.Context, d time.Duration) error {
	if r.Sleep != nil {
		return r.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func or(v, def int) int {
	if v <= 0 {
		return def
	}
	return v
}

// Run drives m until it reaches a terminal status, ctx is cancelled, or a
// stopping rule fires. The mission is saved after every step, so an interrupted
// run resumes from where it stopped rather than starting over.
func (r *Runner) Run(ctx context.Context, m *Mission) error {
	if r.Worker == nil || r.Verifier == nil {
		return errors.New("mission: runner needs a worker and a verifier")
	}
	if m == nil {
		return errors.New("mission: nil mission")
	}
	if m.Status.Terminal() {
		return nil
	}

	for {
		if err := ctx.Err(); err != nil {
			// Cancellation is not failure: the mission stays running so it can be
			// resumed. The saved state is already current as of the last step.
			m.Note = "interrupted: " + err.Error()
			r.save(m)
			return err
		}
		if reason := m.BudgetExceeded(); reason != "" {
			return r.finish(m, StatusHalted, reason)
		}

		step, err := r.runStep(ctx, m)
		if err != nil && ctx.Err() != nil {
			m.Note = "interrupted: " + ctx.Err().Error()
			r.save(m)
			return ctx.Err()
		}

		m.Steps = append(m.Steps, step)
		m.Spend.Steps++
		m.Spend.Elapsed += step.Duration
		if r.OnStep != nil {
			r.OnStep(m, step)
		}
		r.save(m)

		switch {
		case step.Verdict.Done:
			return r.finish(m, StatusDone, step.Verdict.Reason)
		case m.consecutiveErrors() >= or(r.MaxConsecutiveErrors, DefaultMaxConsecutiveErrors):
			return r.finish(m, StatusFailed,
				fmt.Sprintf("%d steps failed in a row; last error: %s", m.consecutiveErrors(), oneLine(step.Err)))
		case m.consecutiveNoProgress() >= or(r.MaxNoProgress, DefaultMaxNoProgress):
			return r.finish(m, StatusHalted,
				fmt.Sprintf("%d steps in a row made no progress; last reason: %s",
					m.consecutiveNoProgress(), oneLine(step.Verdict.Reason)))
		}
	}
}

// runStep performs one work-and-verify cycle, retrying the work on transient
// failure with exponential backoff.
func (r *Runner) runStep(ctx context.Context, m *Mission) (Step, error) {
	step := Step{N: m.Spend.Steps + 1, StartedAt: r.now()}
	instruction := r.instruction(m)

	var summary string
	var lastErr error
	maxAttempts := or(r.MaxAttempts, DefaultMaxAttempts)
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		step.Attempts = attempt
		summary, lastErr = r.Worker.Work(ctx, instruction)
		if lastErr == nil {
			break
		}
		if ctx.Err() != nil {
			step.Duration = r.now().Sub(step.StartedAt)
			step.Err = lastErr.Error()
			return step, lastErr
		}
		if attempt < maxAttempts {
			// A provider hiccup should cost a pause, not the mission.
			delay := retryBaseDelay << (attempt - 1)
			if delay > retryMaxDelay {
				delay = retryMaxDelay
			}
			if err := r.sleep(ctx, delay); err != nil {
				step.Duration = r.now().Sub(step.StartedAt)
				step.Err = lastErr.Error()
				return step, err
			}
		}
	}

	step.Duration = r.now().Sub(step.StartedAt)
	step.Summary = strings.TrimSpace(summary)
	if lastErr != nil {
		step.Err = lastErr.Error()
		// A failed step is never "progress", and is not sent to the verifier:
		// there is no work to judge.
		step.Verdict = Verdict{Reason: "step failed", Next: "Recover from the error above, then continue."}
		return step, nil
	}

	verdict, err := r.Verifier.Verify(ctx, m, step.Summary)
	if err != nil {
		// Verification failing is not the same as the work failing. Assume no
		// progress so the stall rule still applies, and say why.
		step.Verdict = Verdict{Reason: "verification unavailable: " + oneLine(err.Error())}
		return step, nil
	}
	step.Verdict = verdict
	return step, nil
}

// instruction builds the prompt for the next increment: the goal, the test it
// will be judged against, the recent history, and whatever the verifier asked
// for next.
func (r *Runner) instruction(m *Mission) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are working toward a goal across many steps.\n\nGOAL: %s\n\nDONE WHEN: %s\n\n", m.Goal, m.DoneWhen)
	fmt.Fprintf(&b, "PROGRESS SO FAR:\n%s\n\n", m.Progress(or(r.ProgressWindow, DefaultProgressWindow)))
	if next := strings.TrimSpace(m.LastVerdict().Next); next != "" {
		fmt.Fprintf(&b, "NEXT: %s\n\n", next)
	}
	b.WriteString("Do the next increment of work now. Keep it to a single coherent piece — " +
		"something you can finish and describe in this turn — rather than trying to complete everything at once. " +
		"Then reply with a short factual summary of what you actually did and what you verified. " +
		"Do not claim the goal is complete unless you have checked it.")
	return b.String()
}

func (r *Runner) finish(m *Mission, st Status, note string) error {
	m.Status = st
	m.Note = strings.TrimSpace(note)
	r.save(m)
	return nil
}

func (r *Runner) save(m *Mission) {
	if r.Store == nil {
		return
	}
	// A failed save must not end the run: the work already happened, and the
	// next step will try again.
	if err := r.Store.Save(m); err != nil && r.OnStep != nil {
		r.OnStep(m, Step{N: m.Spend.Steps, Err: "could not save mission: " + err.Error()})
	}
}

// ---- agent-backed worker and verifier ----

// AgentWorker runs increments through a [core.Agent] on one growing transcript.
type AgentWorker struct {
	Agent    *core.Agent
	Messages *[]sdk.ChatCompletionMessage
}

// Work runs one turn and returns the assistant's closing message.
func (w *AgentWorker) Work(ctx context.Context, instruction string) (string, error) {
	if w.Agent == nil || w.Messages == nil {
		return "", errors.New("mission: worker needs an agent and a transcript")
	}
	before := len(*w.Messages)
	if err := w.Agent.RunUserTurn(ctx, w.Messages, instruction); err != nil {
		// With Agent.CheckpointOnError the partial turn is still on the
		// transcript, so the next step sees what was attempted.
		return lastAssistantText(*w.Messages, before), err
	}
	return lastAssistantText(*w.Messages, before), nil
}

func lastAssistantText(msgs []sdk.ChatCompletionMessage, from int) string {
	for i := len(msgs) - 1; i >= from && i >= 0; i-- {
		if msgs[i].Role == sdk.ChatMessageRoleAssistant && strings.TrimSpace(msgs[i].Content) != "" {
			return strings.TrimSpace(msgs[i].Content)
		}
	}
	return ""
}

const verifierSystem = `You are verifying whether a long-running task is finished.
You are given the goal, its completion test, the history, and what the last step reported.
Judge only what is evidenced. An agent reporting success is not evidence that the test passed.
Reply with one JSON object and nothing else:
{"done": bool, "progress": bool, "reason": "one sentence", "next": "the single next instruction"}
- done: true only if the completion test is demonstrably met.
- progress: true if the last step moved the task forward, even slightly.
- next: what to do next; empty when done is true.`

// AgentVerifier asks the model, in a separate context, whether the goal is met.
//
// It is deliberately a side call rather than a question inside the working
// transcript: an agent asked mid-conversation whether it is finished tends to
// agree with itself, and the fresh context costs a fraction of a full turn.
type AgentVerifier struct {
	Client core.StreamClient
	// ProgressWindow is how many recent steps the verifier sees.
	ProgressWindow int
}

// Verify judges the latest step.
func (v *AgentVerifier) Verify(ctx context.Context, m *Mission, lastSummary string) (Verdict, error) {
	if v.Client == nil {
		return Verdict{}, errors.New("mission: verifier needs a client")
	}
	prompt := fmt.Sprintf("GOAL: %s\n\nDONE WHEN: %s\n\nHISTORY:\n%s\n\nLAST STEP REPORTED:\n%s",
		m.Goal, m.DoneWhen, m.Progress(or(v.ProgressWindow, DefaultProgressWindow)), strings.TrimSpace(lastSummary))

	out, err := core.SideChat(ctx, v.Client, verifierSystem, prompt)
	if err != nil {
		return Verdict{}, err
	}
	return parseVerdict(out)
}

// parseVerdict reads the verifier's JSON, tolerating the code fences and prose
// models wrap it in.
func parseVerdict(s string) (Verdict, error) {
	raw := strings.TrimSpace(s)
	if i := strings.Index(raw, "{"); i >= 0 {
		if j := strings.LastIndex(raw, "}"); j > i {
			raw = raw[i : j+1]
		}
	}
	var v Verdict
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return Verdict{}, fmt.Errorf("mission: could not read verdict from %q: %w", oneLine(s), err)
	}
	// A verdict of done with no reason is unfalsifiable; keep something useful.
	if v.Done && strings.TrimSpace(v.Reason) == "" {
		v.Reason = "verifier reported the completion test met"
	}
	return v, nil
}
