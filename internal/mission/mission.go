// Package mission carries a goal across many agent turns.
//
// A chat turn ends when the model stops calling tools. A mission does not: it
// ends when its goal is met, its budget runs out, or it stops making progress.
// The loop that gets it there is deliberately small — work, verify, record,
// decide — because the durable state and the stopping rules are what make a run
// survive hours, not a clever planner.
//
// Everything is persisted after every step, so a mission outlives the process
// that started it and can be resumed.
package mission

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Status is where a mission stands.
type Status string

const (
	// StatusRunning means the loop may continue.
	StatusRunning Status = "running"
	// StatusDone means verification accepted the goal as met.
	StatusDone Status = "done"
	// StatusHalted means a stopping rule fired: budget, repeated failure, or no progress.
	StatusHalted Status = "halted"
	// StatusFailed means the loop could not continue at all.
	StatusFailed Status = "failed"
)

// Terminal reports whether no further work will happen.
func (s Status) Terminal() bool { return s != StatusRunning }

// Budget bounds a run. A zero field means unbounded, except MaxSteps, which
// [Budget].withDefaults floors at a sane value so a misconfigured mission cannot
// spin forever.
type Budget struct {
	MaxSteps     int           `json:"maxSteps,omitempty"`
	MaxWallClock time.Duration `json:"maxWallClock,omitempty"`
	MaxCostUSD   float64       `json:"maxCostUsd,omitempty"`
}

// DefaultMaxSteps bounds a mission that did not set its own step budget.
const DefaultMaxSteps = 200

func (b Budget) withDefaults() Budget {
	if b.MaxSteps <= 0 {
		b.MaxSteps = DefaultMaxSteps
	}
	return b
}

// Spend is what a run has consumed so far.
type Spend struct {
	Steps   int           `json:"steps"`
	Elapsed time.Duration `json:"elapsed"`
	CostUSD float64       `json:"costUsd,omitempty"`
}

// Verdict is the verifier's reading of one step.
type Verdict struct {
	// Done reports the goal met against the mission's own criteria.
	Done bool `json:"done"`
	// Progress reports that this step moved things forward. Repeated false is a
	// stopping rule: an agent that is stuck usually keeps going confidently.
	Progress bool `json:"progress"`
	// Reason is the verifier's justification, kept for the audit trail.
	Reason string `json:"reason,omitempty"`
	// Next is the instruction to carry into the following step.
	Next string `json:"next,omitempty"`
}

// Step is one work-plus-verification cycle.
type Step struct {
	N         int           `json:"n"`
	StartedAt time.Time     `json:"startedAt"`
	Duration  time.Duration `json:"duration"`
	Summary   string        `json:"summary,omitempty"`
	Verdict   Verdict       `json:"verdict"`
	Err       string        `json:"err,omitempty"`
	// Attempts counts tries including retries after a transient failure.
	Attempts int `json:"attempts,omitempty"`
}

// Mission is the durable record of a goal being worked on.
type Mission struct {
	ID string `json:"id"`
	// Goal is what the user asked for, verbatim.
	Goal string `json:"goal"`
	// DoneWhen states the completion test. Without one the verifier has nothing
	// to judge against and a long run drifts, so it is required.
	DoneWhen  string    `json:"doneWhen"`
	Status    Status    `json:"status"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	Budget    Budget    `json:"budget"`
	Spend     Spend     `json:"spend"`
	Steps     []Step    `json:"steps,omitempty"`
	// SessionID links to the transcript this mission drove, when sessions are on.
	SessionID string `json:"sessionId,omitempty"`
	// Note records why the mission reached its final status.
	Note string `json:"note,omitempty"`
}

// New builds a running mission. goal and doneWhen are both required: a mission
// with no completion test cannot be verified, only abandoned.
func New(id, goal, doneWhen string, b Budget) (*Mission, error) {
	id = strings.TrimSpace(id)
	goal = strings.TrimSpace(goal)
	doneWhen = strings.TrimSpace(doneWhen)
	if id == "" {
		return nil, errors.New("mission: id is required")
	}
	if goal == "" {
		return nil, errors.New("mission: goal is required")
	}
	if doneWhen == "" {
		return nil, errors.New("mission: done-when is required (state how completion is checked)")
	}
	now := time.Now().UTC()
	return &Mission{
		ID:        id,
		Goal:      goal,
		DoneWhen:  doneWhen,
		Status:    StatusRunning,
		CreatedAt: now,
		UpdatedAt: now,
		Budget:    b.withDefaults(),
	}, nil
}

// LastVerdict returns the most recent verdict, or the zero value.
func (m *Mission) LastVerdict() Verdict {
	if m == nil || len(m.Steps) == 0 {
		return Verdict{}
	}
	return m.Steps[len(m.Steps)-1].Verdict
}

// BudgetExceeded reports the first budget limit reached, or "".
func (m *Mission) BudgetExceeded() string {
	b := m.Budget.withDefaults()
	if b.MaxSteps > 0 && m.Spend.Steps >= b.MaxSteps {
		return fmt.Sprintf("step budget reached (%d)", b.MaxSteps)
	}
	if b.MaxWallClock > 0 && m.Spend.Elapsed >= b.MaxWallClock {
		return fmt.Sprintf("time budget reached (%s)", b.MaxWallClock)
	}
	if b.MaxCostUSD > 0 && m.Spend.CostUSD >= b.MaxCostUSD {
		return fmt.Sprintf("cost budget reached ($%.2f)", b.MaxCostUSD)
	}
	return ""
}

// consecutiveNoProgress counts trailing steps that reported no progress.
func (m *Mission) consecutiveNoProgress() int {
	n := 0
	for i := len(m.Steps) - 1; i >= 0; i-- {
		if m.Steps[i].Verdict.Progress || m.Steps[i].Verdict.Done {
			break
		}
		n++
	}
	return n
}

// consecutiveErrors counts trailing steps that failed outright.
func (m *Mission) consecutiveErrors() int {
	n := 0
	for i := len(m.Steps) - 1; i >= 0; i-- {
		if m.Steps[i].Err == "" {
			break
		}
		n++
	}
	return n
}

// Progress renders a compact history for the next instruction. Only the tail is
// included: the whole point of a mission is that its history outgrows a context
// window.
func (m *Mission) Progress(maxSteps int) string {
	if len(m.Steps) == 0 {
		return "(nothing done yet)"
	}
	if maxSteps <= 0 || maxSteps > len(m.Steps) {
		maxSteps = len(m.Steps)
	}
	var b strings.Builder
	if skipped := len(m.Steps) - maxSteps; skipped > 0 {
		fmt.Fprintf(&b, "(%d earlier steps omitted)\n", skipped)
	}
	for _, s := range m.Steps[len(m.Steps)-maxSteps:] {
		fmt.Fprintf(&b, "step %d: ", s.N)
		switch {
		case s.Err != "":
			fmt.Fprintf(&b, "FAILED — %s\n", oneLine(s.Err))
		case s.Verdict.Done:
			fmt.Fprintf(&b, "%s [verified complete]\n", oneLine(s.Summary))
		case !s.Verdict.Progress:
			fmt.Fprintf(&b, "%s [no progress: %s]\n", oneLine(s.Summary), oneLine(s.Verdict.Reason))
		default:
			fmt.Fprintf(&b, "%s\n", oneLine(s.Summary))
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func oneLine(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	const max = 300
	if len(s) > max {
		return s[:max] + "…"
	}
	return s
}

// ---- persistence ----

// Store reads and writes missions under Dir.
type Store struct{ Dir string }

// Path is the file backing mission id.
func (s Store) Path(id string) string {
	return filepath.Join(s.Dir, "mission_"+id+".json")
}

// Save writes the mission atomically: a crash mid-write must not destroy the
// record of hours of work.
func (s Store) Save(m *Mission) error {
	if m == nil {
		return errors.New("mission: nil mission")
	}
	if strings.TrimSpace(s.Dir) == "" {
		return errors.New("mission: store dir is empty")
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	m.UpdatedAt = time.Now().UTC()
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.Dir, ".mission-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, s.Path(m.ID))
}

// Load reads one mission by id.
func (s Store) Load(id string) (*Mission, error) {
	data, err := os.ReadFile(s.Path(id))
	if err != nil {
		return nil, err
	}
	var m Mission
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("mission %q: %w", id, err)
	}
	return &m, nil
}

// List returns every mission in the store, newest update first.
func (s Store) List() ([]*Mission, error) {
	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []*Mission
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, "mission_") || !strings.HasSuffix(name, ".json") {
			continue
		}
		id := strings.TrimSuffix(strings.TrimPrefix(name, "mission_"), ".json")
		m, err := s.Load(id)
		if err != nil {
			continue // a corrupt file must not hide the healthy ones
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out, nil
}
