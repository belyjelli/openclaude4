package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/gitlawb/openclaude4/internal/config"
	"github.com/gitlawb/openclaude4/internal/core"
	ocrpc "github.com/gitlawb/openclaude4/internal/grpc"
	"github.com/gitlawb/openclaude4/internal/mcp"
	"github.com/gitlawb/openclaude4/internal/providers"
	"github.com/gitlawb/openclaude4/internal/providers/openaicomp"
	"github.com/gitlawb/openclaude4/internal/skills"
	"github.com/gitlawb/openclaude4/internal/tools"
	"github.com/spf13/cobra"
	"google.golang.org/grpc"
)

var serveCmd = &cobra.Command{
	Use:   "serve",
	Short: "Start the OpenClaude gRPC API (same kernel as chat/TUI)",
	Long: `Loads the same config as the REPL, listens for gRPC, and serves openclaude.v4.AgentService.

Listen address: --listen, or env OPENCLAUDE_GRPC_ADDR, or default 127.0.0.1:50051 (loopback).
The server runs tools with the privileges of this process, so binding it to a non-loopback
address exposes those tools to the network: set OPENCLAUDE_GRPC_TOKEN and have clients send
it as the "authorization: Bearer <token>" metadata header. Binding a non-loopback address
without a token is refused; --insecure-no-auth overrides that for a trusted, isolated network.
Session files use the same rules as the REPL (see docs/CONFIG.md); ChatRequest.session_id binds a stream to an on-disk session when persistence is enabled.`,
	RunE: runServe,
}

func init() {
	serveCmd.Flags().String("listen", "", "gRPC listen address (overrides OPENCLAUDE_GRPC_ADDR; default 127.0.0.1:50051)")
	serveCmd.Flags().Bool("insecure-no-auth", false, "allow a non-loopback listen address with no OPENCLAUDE_GRPC_TOKEN set")
	rootCmd.AddCommand(serveCmd)
}

func runServe(cmd *cobra.Command, _ []string) error {
	if err := config.Validate(); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return err
	}

	client, err := providers.NewStreamClient()
	if err != nil {
		switch {
		case errors.Is(err, openaicomp.ErrMissingAPIKey):
			_, _ = fmt.Fprintln(os.Stderr, "Error: set OPENAI_API_KEY (or use --provider ollama / gemini / openrouter as appropriate).")
			return err
		case errors.Is(err, openaicomp.ErrMissingOpenRouterKey):
			_, _ = fmt.Fprintln(os.Stderr, "Error: set OPENROUTER_KEY or OPENROUTER_API_KEY for provider openrouter.")
			return err
		case errors.Is(err, openaicomp.ErrMissingOpenRouterOrOpenAIKey):
			_, _ = fmt.Fprintln(os.Stderr, "Error: set OPENAI_API_KEY or OPENROUTER_KEY when OPENAI_BASE_URL targets OpenRouter.")
			return err
		case errors.Is(err, openaicomp.ErrMissingGeminiKey):
			_, _ = fmt.Fprintln(os.Stderr, "Error: set GEMINI_API_KEY or GOOGLE_API_KEY for provider gemini.")
			return err
		case errors.Is(err, openaicomp.ErrMissingGitHubToken):
			_, _ = fmt.Fprintln(os.Stderr, "Error: set GITHUB_TOKEN or GITHUB_PAT for provider github.")
			return err
		case errors.Is(err, providers.ErrCodexNotImplemented):
			_, _ = fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			return err
		}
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
		_, _ = fmt.Fprintf(os.Stderr, "openclaude: skills: %v (continuing without skills)\n", err)
		skillCat = skills.EmptyCatalog()
	}
	reg := tools.NewDefaultRegistry(skillCat)
	mcpServers, _, _ := mcp.ResolveFromEnvironment()
	mcpMgr := mcp.ConnectAndRegister(ctx, reg, mcpServers, os.Stderr)
	defer mcpMgr.Close()

	var taskSlot atomic.Pointer[core.Agent]
	reg.Register(core.NewTaskTool(func() *core.Agent {
		return taskSlot.Load()
	}))

	autoApprove := strings.EqualFold(os.Getenv("OPENCLAUDE_AUTO_APPROVE_TOOLS"), "1") ||
		strings.EqualFold(os.Getenv("OPENCLAUDE_AUTO_APPROVE_TOOLS"), "true")

	addr, _ := cmd.Flags().GetString("listen")
	if strings.TrimSpace(addr) == "" {
		addr = strings.TrimSpace(os.Getenv("OPENCLAUDE_GRPC_ADDR"))
	}
	if addr == "" {
		addr = defaultGRPCAddr
	}

	token := strings.TrimSpace(os.Getenv("OPENCLAUDE_GRPC_TOKEN"))
	insecure, _ := cmd.Flags().GetBool("insecure-no-auth")
	if err := checkServeExposure(addr, token, insecure); err != nil {
		return err
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", addr, err)
	}
	_, _ = fmt.Fprintf(os.Stderr, "openclaude gRPC listening on %s (openclaude.v4.AgentService)\n", ln.Addr().String())
	if token == "" {
		_, _ = fmt.Fprintln(os.Stderr, "warning: no OPENCLAUDE_GRPC_TOKEN set; any local process can drive this agent")
	}

	var opts []grpc.ServerOption
	if token != "" {
		opts = append(opts,
			grpc.UnaryInterceptor(ocrpc.UnaryTokenAuth(token)),
			grpc.StreamInterceptor(ocrpc.StreamTokenAuth(token)),
		)
	}
	gs := grpc.NewServer(opts...)
	k := ocrpc.Kernel{
		Client:        client,
		Registry:      reg,
		AutoApprove:   autoApprove,
		TaskParent:    &taskSlot,
		MCPManager:    mcpMgr,
		AgentProfiles: config.LoadAgentProfiles(),
		Session: ocrpc.SessionOpts{
			Disabled: config.SessionDisabled(),
			Dir:      config.EffectiveSessionDir(),
		},
	}
	ocrpc.Register(gs, k)

	if err := gs.Serve(ln); err != nil {
		return err
	}
	return nil
}
