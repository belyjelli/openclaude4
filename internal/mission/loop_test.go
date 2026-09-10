package mission

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// scriptedWorker returns queued results in order, then repeats the last one.
type scriptedWorker struct {
	results      []string
	errs         []error
	instructions []string
	calls        int
}

func (w *scriptedWorker) Work(_ context.Context, instruction string) (string, error) {
	w.instructions = append(w.instructions, instruction)
	i := w.calls
	w.calls++
	var res string
	var err error
	if len(w.results) > 0 {
		res = w.results[min(i, len(w.results)-1)]
	}
	if len(w.errs) > 0 {
		err = w.errs[min(i, len(w.errs)-1)]
	}
	return res, err
}

type scriptedVerifier struct {
	verdicts []Verdict
	err      error
	calls    int
}

func (v *scriptedVerifier) Verify(context.Context, *Mission, string) (Verdict, error) {
	i := v.calls
	v.calls++
	if v.err != nil {
		return Verdict{}, v.err
	}
	if len(v.verdicts) == 0 {
		return Verdict{}, nil
	}
	return v.verdicts[min(i, len(v.verdicts)-1)], nil
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func testRunner(t *testing.T, w Worker, v Verifier) (*Runner, *Store) {
	t.Helper()
	st := &Store{Dir: t.TempDir()}
	return &Runner{
		Worker:   w,
		Verifier: v,
		Store:    st,
		// No real waiting in tests; backoff is asserted separately.
		Sleep: func(context.Context, time.Duration) error { return nil },
	}, st
}

func newTestMission(t *testing.T, b Budget) *Mission {
	t.Helper()
	m, err := New("m1", "make the tests pass", "go test ./... exits zero", b)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestRun_StopsWhenVerifierSaysDone(t *testing.T) {
	w := &scriptedWorker{results: []string{"fixed the parser"}}
	v := &scriptedVerifier{verdicts: []Verdict{{Done: true, Progress: true, Reason: "suite is green"}}}
	r, store := testRunner(t, w, v)
	m := newTestMission(t, Budget{})

	if err := r.Run(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if m.Status != StatusDone {
		t.Fatalf("status = %s, want done", m.Status)
	}
	if w.calls != 1 {
		t.Fatalf("worker ran %d times, want 1", w.calls)
	}
	if m.Note != "suite is green" {
		t.Errorf("note = %q", m.Note)
	}

	// The terminal state must be on disk, not just in memory.
	got, err := store.Load("m1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusDone || len(got.Steps) != 1 {
		t.Fatalf("persisted mission = %+v", got)
	}
}

func TestRun_HaltsOnStepBudget(t *testing.T) {
	w := &scriptedWorker{results: []string{"did a bit"}}
	v := &scriptedVerifier{verdicts: []Verdict{{Progress: true}}}
	r, _ := testRunner(t, w, v)
	m := newTestMission(t, Budget{MaxSteps: 4})

	if err := r.Run(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if m.Status != StatusHalted {
		t.Fatalf("status = %s, want halted", m.Status)
	}
	if m.Spend.Steps != 4 {
		t.Fatalf("ran %d steps, want exactly the budget of 4", m.Spend.Steps)
	}
	if !strings.Contains(m.Note, "step budget") {
		t.Errorf("note = %q", m.Note)
	}
}

func TestRun_HaltsOnWallClockBudget(t *testing.T) {
	// A clock that advances a minute per reading, so elapsed time accrues
	// without the test waiting.
	now := time.Unix(0, 0).UTC()
	w := &scriptedWorker{results: []string{"working"}}
	v := &scriptedVerifier{verdicts: []Verdict{{Progress: true}}}
	r, _ := testRunner(t, w, v)
	r.Now = func() time.Time {
		now = now.Add(time.Minute)
		return now
	}
	m := newTestMission(t, Budget{MaxWallClock: 3 * time.Minute})

	if err := r.Run(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if m.Status != StatusHalted || !strings.Contains(m.Note, "time budget") {
		t.Fatalf("status=%s note=%q", m.Status, m.Note)
	}
}

// The rule that matters most for an unattended run: an agent that keeps working
// but stops achieving anything has to be stopped.
func TestRun_HaltsOnRepeatedNoProgress(t *testing.T) {
	w := &scriptedWorker{results: []string{"tried again"}}
	v := &scriptedVerifier{verdicts: []Verdict{{Progress: false, Reason: "same failure as before"}}}
	r, _ := testRunner(t, w, v)
	r.MaxNoProgress = 3
	m := newTestMission(t, Budget{MaxSteps: 100})

	if err := r.Run(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if m.Status != StatusHalted {
		t.Fatalf("status = %s, want halted", m.Status)
	}
	if m.Spend.Steps != 3 {
		t.Fatalf("ran %d steps, want to stop after 3 stalled ones", m.Spend.Steps)
	}
	if !strings.Contains(m.Note, "no progress") {
		t.Errorf("note = %q", m.Note)
	}
}

// A single good step resets the stall counter.
func TestRun_ProgressResetsStallCounter(t *testing.T) {
	w := &scriptedWorker{results: []string{"a", "b", "c", "d"}}
	v := &scriptedVerifier{verdicts: []Verdict{
		{Progress: false}, {Progress: false}, {Progress: true}, {Done: true, Progress: true, Reason: "finished"},
	}}
	r, _ := testRunner(t, w, v)
	r.MaxNoProgress = 3
	m := newTestMission(t, Budget{MaxSteps: 100})

	if err := r.Run(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if m.Status != StatusDone {
		t.Fatalf("status = %s, want done (the stall counter should have reset)", m.Status)
	}
	if m.Spend.Steps != 4 {
		t.Fatalf("ran %d steps, want 4", m.Spend.Steps)
	}
}

func TestRun_FailsAfterRepeatedErrors(t *testing.T) {
	w := &scriptedWorker{errs: []error{errors.New("provider exploded")}}
	v := &scriptedVerifier{}
	r, _ := testRunner(t, w, v)
	r.MaxAttempts = 2
	r.MaxConsecutiveErrors = 2
	m := newTestMission(t, Budget{MaxSteps: 100})

	if err := r.Run(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if m.Status != StatusFailed {
		t.Fatalf("status = %s, want failed", m.Status)
	}
	if m.Spend.Steps != 2 {
		t.Fatalf("ran %d steps, want to give up after 2", m.Spend.Steps)
	}
	// Each step should have exhausted its retries.
	if got := m.Steps[0].Attempts; got != 2 {
		t.Errorf("attempts = %d, want 2", got)
	}
	if v.calls != 0 {
		t.Errorf("verifier ran %d times; a failed step has no work to judge", v.calls)
	}
}

// A transient failure costs a retry, not the mission.
func TestRun_RetriesTransientFailure(t *testing.T) {
	w := &scriptedWorker{
		results: []string{"", "recovered and did the work"},
		errs:    []error{errors.New("temporary network blip"), nil},
	}
	v := &scriptedVerifier{verdicts: []Verdict{{Done: true, Progress: true, Reason: "ok"}}}
	r, _ := testRunner(t, w, v)
	r.MaxAttempts = 3
	m := newTestMission(t, Budget{})

	if err := r.Run(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if m.Status != StatusDone {
		t.Fatalf("status = %s, want done", m.Status)
	}
	if m.Spend.Steps != 1 {
		t.Fatalf("recorded %d steps; a retry is part of one step", m.Spend.Steps)
	}
	if m.Steps[0].Attempts != 2 {
		t.Errorf("attempts = %d, want 2", m.Steps[0].Attempts)
	}
	if m.Steps[0].Err != "" {
		t.Errorf("a step that eventually succeeded should not record an error: %q", m.Steps[0].Err)
	}
}

func TestRun_BackoffGrows(t *testing.T) {
	var delays []time.Duration
	w := &scriptedWorker{errs: []error{errors.New("down")}}
	r, _ := testRunner(t, w, &scriptedVerifier{})
	r.Sleep = func(_ context.Context, d time.Duration) error {
		delays = append(delays, d)
		return nil
	}
	r.MaxAttempts = 4
	r.MaxConsecutiveErrors = 1
	m := newTestMission(t, Budget{})

	if err := r.Run(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if len(delays) != 3 { // one pause between each of 4 attempts
		t.Fatalf("delays = %v, want 3", delays)
	}
	for i := 1; i < len(delays); i++ {
		if delays[i] <= delays[i-1] {
			t.Fatalf("backoff did not grow: %v", delays)
		}
	}
}

// Verification failing is not the work failing, but it must not be read as
// success either.
func TestRun_VerifierErrorCountsAsNoProgress(t *testing.T) {
	w := &scriptedWorker{results: []string{"did something"}}
	v := &scriptedVerifier{err: errors.New("verifier offline")}
	r, _ := testRunner(t, w, v)
	r.MaxNoProgress = 2
	m := newTestMission(t, Budget{MaxSteps: 100})

	if err := r.Run(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if m.Status != StatusHalted {
		t.Fatalf("status = %s, want halted", m.Status)
	}
	if !strings.Contains(m.Steps[0].Verdict.Reason, "verification unavailable") {
		t.Errorf("reason = %q", m.Steps[0].Verdict.Reason)
	}
}

// Cancellation leaves the mission resumable rather than marking it failed.
func TestRun_CancellationKeepsMissionResumable(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	w := &scriptedWorker{results: []string{"step"}}
	v := &scriptedVerifier{verdicts: []Verdict{{Progress: true}}}
	r, store := testRunner(t, w, v)
	r.OnStep = func(m *Mission, _ Step) {
		if m.Spend.Steps == 2 {
			cancel()
		}
	}
	m := newTestMission(t, Budget{MaxSteps: 100})

	err := r.Run(ctx, m)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if m.Status != StatusRunning {
		t.Fatalf("status = %s; an interrupted mission must stay resumable", m.Status)
	}
	saved, err := store.Load("m1")
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Steps) != 2 {
		t.Fatalf("persisted %d steps, want the work done before cancelling", len(saved.Steps))
	}
}

// The instruction is what carries state between steps, since the transcript
// cannot hold hours of history.
func TestInstruction_CarriesGoalHistoryAndNext(t *testing.T) {
	w := &scriptedWorker{results: []string{"first thing", "second thing"}}
	v := &scriptedVerifier{verdicts: []Verdict{
		{Progress: true, Next: "now update the docs"},
		{Done: true, Progress: true, Reason: "done"},
	}}
	r, _ := testRunner(t, w, v)
	m := newTestMission(t, Budget{})

	if err := r.Run(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if len(w.instructions) != 2 {
		t.Fatalf("got %d instructions", len(w.instructions))
	}
	first := w.instructions[0]
	if !strings.Contains(first, m.Goal) || !strings.Contains(first, m.DoneWhen) {
		t.Errorf("first instruction lacks goal or completion test:\n%s", first)
	}
	if !strings.Contains(first, "nothing done yet") {
		t.Errorf("first instruction should say the history is empty:\n%s", first)
	}
	second := w.instructions[1]
	if !strings.Contains(second, "first thing") {
		t.Errorf("second instruction lacks the previous step's summary:\n%s", second)
	}
	if !strings.Contains(second, "now update the docs") {
		t.Errorf("second instruction lacks the verifier's next step:\n%s", second)
	}
}

func TestRun_ResumesTerminalMissionAsNoOp(t *testing.T) {
	w := &scriptedWorker{results: []string{"x"}}
	r, _ := testRunner(t, w, &scriptedVerifier{})
	m := newTestMission(t, Budget{})
	m.Status = StatusDone

	if err := r.Run(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if w.calls != 0 {
		t.Fatal("a finished mission should not do more work")
	}
}

func TestRun_RequiresWorkerAndVerifier(t *testing.T) {
	m := newTestMission(t, Budget{})
	if err := (&Runner{}).Run(context.Background(), m); err == nil {
		t.Fatal("expected an error")
	}
}

func TestParseVerdict(t *testing.T) {
	cases := []struct {
		name, in string
		want     Verdict
		wantErr  bool
	}{
		{name: "plain", in: `{"done":true,"progress":true,"reason":"green","next":""}`,
			want: Verdict{Done: true, Progress: true, Reason: "green"}},
		{name: "fenced", in: "```json\n{\"done\":false,\"progress\":true,\"reason\":\"partway\",\"next\":\"keep going\"}\n```",
			want: Verdict{Progress: true, Reason: "partway", Next: "keep going"}},
		{name: "prose around it", in: "Here is my judgement:\n{\"done\":false,\"progress\":false,\"reason\":\"stuck\"}\nHope that helps.",
			want: Verdict{Reason: "stuck"}},
		{name: "done with no reason gets one", in: `{"done":true,"progress":true}`,
			want: Verdict{Done: true, Progress: true, Reason: "verifier reported the completion test met"}},
		{name: "not json", in: "I think it is done!", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseVerdict(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}
