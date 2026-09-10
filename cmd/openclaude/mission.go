package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gitlawb/openclaude4/internal/bashv2"
	"github.com/gitlawb/openclaude4/internal/config"
	"github.com/gitlawb/openclaude4/internal/core"
	"github.com/gitlawb/openclaude4/internal/mcp"
	"github.com/gitlawb/openclaude4/internal/mission"
	"github.com/gitlawb/openclaude4/internal/providers"
	"github.com/gitlawb/openclaude4/internal/session"
	"github.com/gitlawb/openclaude4/internal/skills"
	"github.com/gitlawb/openclaude4/internal/toolpolicy"
	"github.com/gitlawb/openclaude4/internal/tools"
	sdk "github.com/sashabaranov/go-openai"
	"github.com/spf13/cobra"
)

var missionCmd = &cobra.Command{
	Use:   "mission",
	Short: "Work toward a goal across many turns, unattended",
	Long: `A chat turn ends when the model stops calling tools. A mission ends when its goal
is met, its budget runs out, or it stops making progress.

Each step does one increment of work, a separate verification pass judges it against
the mission's completion test, and the result is written to disk before the next step
starts — so a run survives a crash and can be resumed.

Unattended runs approve their own tool calls. Read the safety notes in
docs/MISSION.md before using --yes outside a container.`,
}

var missionRunCmd = &cobra.Command{
	Use:   "run <goal>",
	Short: "Start a new mission",
	Args:  cobra.MinimumNArgs(1),
	RunE:  runMissionRun,
}

var missionListCmd = &cobra.Command{
	Use:   "list",
	Short: "List saved missions",
	RunE:  runMissionList,
}

var missionShowCmd = &cobra.Command{
	Use:   "show <id>",
	Short: "Show a mission and its step history",
	Args:  cobra.ExactArgs(1),
	RunE:  runMissionShow,
}

var missionResumeCmd = &cobra.Command{
	Use:   "resume <id>",
	Short: "Continue an interrupted mission",
	Args:  cobra.ExactArgs(1),
	RunE:  runMissionResume,
}

func init() {
	missionRunCmd.Flags().String("done-when", "", "how completion is checked (required; this is what the verifier judges against)")
	missionRunCmd.Flags().Int("max-steps", 0, fmt.Sprintf("stop after this many steps (default %d)", mission.DefaultMaxSteps))
	missionRunCmd.Flags().Duration("max-time", 0, "stop after this much wall-clock time (e.g. 8h)")
	missionRunCmd.Flags().Float64("max-cost", 0, "stop after this much reported spend in USD")
	missionRunCmd.Flags().String("id", "", "mission id (default: generated)")
	missionRunCmd.Flags().Bool("yes", false, "approve tool calls automatically (required for an unattended run)")

	missionResumeCmd.Flags().Bool("yes", false, "approve tool calls automatically")
	missionResumeCmd.Flags().Int("max-steps", 0, "raise the step budget before resuming")
	missionResumeCmd.Flags().Duration("max-time", 0, "raise the time budget before resuming")

	missionCmd.AddCommand(missionRunCmd, missionListCmd, missionShowCmd, missionResumeCmd)
	rootCmd.AddCommand(missionCmd)
}

// missionStore keeps missions beside session transcripts.
func missionStore() *mission.Store {
	dir := strings.TrimSpace(config.EffectiveSessionDir())
	if dir == "" {
		dir = "."
	}
	return &mission.Store{Dir: dir}
}

// requireUnattendedConsent checks the flag that turns off confirmation, before
// anything is created or run.
func requireUnattendedConsent(cmd *cobra.Command) error {
	if yes, _ := cmd.Flags().GetBool("yes"); yes {
		return nil
	}
	return errors.New("a mission runs unattended, so it needs --yes to approve its own tool calls.\n" +
		"That removes the confirmation prompt for the whole run: read docs/MISSION.md and prefer a container or a scratch checkout")
}

func runMissionRun(cmd *cobra.Command, args []string) error {
	if err := requireUnattendedConsent(cmd); err != nil {
		return err
	}
	goal := strings.TrimSpace(strings.Join(args, " "))
	doneWhen, _ := cmd.Flags().GetString("done-when")
	if strings.TrimSpace(doneWhen) == "" {
		return errors.New("--done-when is required: without a completion test the verifier has nothing to judge, " +
			`and a long run drifts (e.g. --done-when "go test ./... exits zero")`)
	}

	id, _ := cmd.Flags().GetString("id")
	if strings.TrimSpace(id) == "" {
		id = session.NewRandomID()
	}
	maxSteps, _ := cmd.Flags().GetInt("max-steps")
	maxTime, _ := cmd.Flags().GetDuration("max-time")
	maxCost, _ := cmd.Flags().GetFloat64("max-cost")

	m, err := mission.New(id, goal, doneWhen, mission.Budget{
		MaxSteps:     maxSteps,
		MaxWallClock: maxTime,
		MaxCostUSD:   maxCost,
	})
	if err != nil {
		return err
	}
	store := missionStore()
	if err := store.Save(m); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(os.Stderr, "mission %s started\n", m.ID)
	return driveMission(cmd, m, store)
}

func runMissionResume(cmd *cobra.Command, args []string) error {
	if err := requireUnattendedConsent(cmd); err != nil {
		return err
	}
	store := missionStore()
	m, err := store.Load(args[0])
	if err != nil {
		return err
	}
	if maxSteps, _ := cmd.Flags().GetInt("max-steps"); maxSteps > 0 {
		m.Budget.MaxSteps = maxSteps
	}
	if maxTime, _ := cmd.Flags().GetDuration("max-time"); maxTime > 0 {
		m.Budget.MaxWallClock = maxTime
	}
	if m.Status.Terminal() {
		// Resuming a mission that stopped on a budget is the common case, so say
		// what would let it continue rather than just refusing.
		if reason := m.BudgetExceeded(); reason != "" {
			return fmt.Errorf("mission %s is %s (%s); raise it with --max-steps or --max-time to continue",
				m.ID, m.Status, reason)
		}
		return fmt.Errorf("mission %s is %s: %s", m.ID, m.Status, m.Note)
	}
	_, _ = fmt.Fprintf(os.Stderr, "resuming mission %s at step %d\n", m.ID, m.Spend.Steps+1)
	return driveMission(cmd, m, store)
}

// driveMission builds the kernel the same way the chat command does, then hands
// it to the mission runner.
func driveMission(cmd *cobra.Command, m *mission.Mission, store *mission.Store) error {
	if err := config.Validate(); err != nil {
		return err
	}
	client, err := providers.NewStreamClient()
	if err != nil {
		return err
	}

	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	wd, err := filepath.Abs(".")
	if err != nil {
		return err
	}
	ctx = tools.WithWorkDir(ctx, wd)

	skillCat, err := skills.Load(config.SkillDirs())
	if err != nil {
		skillCat = skills.EmptyCatalog()
	}
	reg := tools.NewDefaultRegistry(skillCat)
	mcpServers, _, _ := mcp.ResolveFromEnvironment()
	mcpMgr := mcp.ConnectAndRegister(ctx, reg, mcpServers, os.Stderr)
	defer mcpMgr.Close()

	var taskSlot atomic.Pointer[core.Agent]
	reg.Register(core.NewTaskTool(func() *core.Agent { return taskSlot.Load() }))

	allowG, denyG := config.PermissionsFromViper()
	toolpolicy.ReportInvalidRules(os.Stderr, allowG, denyG)
	permEng := toolpolicy.NewEngine(allowG, denyG)

	bashSess := bashv2.NewSession(bashv2.SessionOpts{
		Config: config.BashV2(),
		Policy: func(toolName string, a map[string]any) (decided bool, allow bool, reason string) {
			o, ok, tag := permEng.Eval(toolName, a)
			if !ok {
				return false, false, ""
			}
			return true, o.Allow, tag
		},
		SafeReadOnlyNoConfirm: tools.IsBashReadOnlyNoConfirm,
	})
	ctx = bashv2.WithSession(ctx, bashSess)

	var messages []sdk.ChatCompletionMessage
	agent := &core.Agent{
		Client:   client,
		Registry: reg,
		Out:      os.Stdout,
		// Deny rules still apply; everything else is approved because nobody is
		// watching.
		PermissionPolicy: func(n string, a map[string]any) (core.PermissionOutcome, bool, string) {
			if o, ok, tag := permEng.Eval(n, a); ok && !o.Allow {
				return o, true, tag
			}
			return core.AllowPermission(), true, "mission_auto_approve"
		},
		// Hours of work must survive a transient stream error.
		CheckpointOnError: true,
	}
	taskSlot.Store(agent)

	runner := &mission.Runner{
		Worker:   &mission.AgentWorker{Agent: agent, Messages: &messages},
		Verifier: &mission.AgentVerifier{Client: client},
		Store:    store,
		OnStep:   printMissionStep,
	}

	err = runner.Run(ctx, m)
	printMissionSummary(os.Stderr, m)
	if errors.Is(err, context.Canceled) {
		_, _ = fmt.Fprintf(os.Stderr, "resume with: openclaude mission resume %s --yes\n", m.ID)
		return nil
	}
	return err
}

func printMissionStep(m *mission.Mission, s mission.Step) {
	status := "ok"
	switch {
	case s.Err != "":
		status = "FAILED"
	case s.Verdict.Done:
		status = "DONE"
	case !s.Verdict.Progress:
		status = "no progress"
	}
	_, _ = fmt.Fprintf(os.Stderr, "\n[mission %s] step %d (%s, %s)\n",
		m.ID, s.N, status, s.Duration.Round(time.Second))
	if s.Err != "" {
		_, _ = fmt.Fprintf(os.Stderr, "  error: %s\n", s.Err)
	}
	if r := strings.TrimSpace(s.Verdict.Reason); r != "" {
		_, _ = fmt.Fprintf(os.Stderr, "  verdict: %s\n", r)
	}
}

func printMissionSummary(w *os.File, m *mission.Mission) {
	_, _ = fmt.Fprintf(w, "\nmission %s: %s\n", m.ID, m.Status)
	if m.Note != "" {
		_, _ = fmt.Fprintf(w, "  %s\n", m.Note)
	}
	_, _ = fmt.Fprintf(w, "  %d steps, %s elapsed", m.Spend.Steps, m.Spend.Elapsed.Round(time.Second))
	if m.Spend.CostUSD > 0 {
		_, _ = fmt.Fprintf(w, ", $%.2f", m.Spend.CostUSD)
	}
	_, _ = fmt.Fprintln(w)
}

func runMissionList(*cobra.Command, []string) error {
	missions, err := missionStore().List()
	if err != nil {
		return err
	}
	if len(missions) == 0 {
		_, _ = fmt.Fprintln(os.Stdout, "no missions yet (start one with: openclaude mission run \"<goal>\" --done-when \"<test>\" --yes)")
		return nil
	}
	for _, m := range missions {
		_, _ = fmt.Fprintf(os.Stdout, "%-24s  %-8s  %3d steps  %-10s  %s\n",
			m.ID, m.Status, m.Spend.Steps, m.Spend.Elapsed.Round(time.Second), oneLineGoal(m.Goal))
	}
	return nil
}

func runMissionShow(_ *cobra.Command, args []string) error {
	m, err := missionStore().Load(args[0])
	if err != nil {
		return err
	}
	w := os.Stdout
	_, _ = fmt.Fprintf(w, "mission:   %s\nstatus:    %s\ngoal:      %s\ndone when: %s\n", m.ID, m.Status, m.Goal, m.DoneWhen)
	if m.Note != "" {
		_, _ = fmt.Fprintf(w, "note:      %s\n", m.Note)
	}
	_, _ = fmt.Fprintf(w, "spend:     %d steps, %s", m.Spend.Steps, m.Spend.Elapsed.Round(time.Second))
	if m.Spend.CostUSD > 0 {
		_, _ = fmt.Fprintf(w, ", $%.2f", m.Spend.CostUSD)
	}
	_, _ = fmt.Fprintf(w, "\n\n%s\n", m.Progress(0))
	return nil
}

func oneLineGoal(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if len(s) > 60 {
		return s[:60] + "…"
	}
	return s
}
