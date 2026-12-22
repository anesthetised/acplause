// Command acplause is an ACP v2 agent that serves an editor over stdio and
// thinks with any OpenAI-compatible Chat Completions API, OpenRouter first.
//
// Configuration comes from the environment:
//
//	ACPLAUSE_API_KEY        API key; default none
//	ACPLAUSE_BASE_URL       API root; default https://openrouter.ai/api/v1
//	ACPLAUSE_DEFAULT_MODEL fallback model ID; default none
//	ACPLAUSE_READ_CONCURRENCY built-in read workers; default 1, range 1..8
//	ACPLAUSE_MAX_ROUNDS     model requests per turn; default 200, 0 disables
//	ACPLAUSE_BASH_TIMEOUT   bash tool timeout; default 30m, 0 disables
//	ACPLAUSE_MCP_TIMEOUT    MCP tool timeout; default 1h, 0 disables
//	ACPLAUSE_TURN_TIMEOUT   accepted turn timeout; default 0 (unlimited)
//	ACPLAUSE_IDLE_TIMEOUT   provider silence; default 2m for headers, 5m for streams, 0 disables
//	ACPLAUSE_MAX_TURN_TOKENS reported input+output tokens per turn; default 0
//	ACPLAUSE_MAX_TURN_COST_USD reported USD per turn; default 0
//	ACPLAUSE_LOG_LEVEL      debug, info, warn or error; default info
//	ACPLAUSE_DATA_DIR       session store directory; default ~/.acplause
//
// stdout carries only protocol messages; logs go to stderr.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/signal"
	"syscall"

	"github.com/anesthetised/acplause/internal/acp"
	"github.com/anesthetised/acplause/internal/agent"
	"github.com/anesthetised/acplause/internal/jsonrpc"
	"github.com/anesthetised/acplause/internal/llm"
	"github.com/anesthetised/acplause/internal/store"
	"github.com/anesthetised/acplause/internal/tools"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "acplause:", err)
		os.Exit(1)
	}
}

func run() error {
	return dispatch(os.Args[1:], os.Getenv, os.Stderr, serve)
}

func serve() error {
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		return err
	}
	// Commands the agent runs inherit its environment; keep the key out of
	// what they can print by accident (ADR 0022).
	os.Unsetenv("ACPLAUSE_API_KEY")
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	client := llm.New(llm.Config{
		API:         cfg.API,
		BaseURL:     cfg.BaseURL,
		APIKey:      cfg.APIKey,
		Header:      providerHeaders(),
		IdleTimeout: cfg.IdleTimeout,
	})
	dir, err := dataDirectory(cfg.DataDir, os.UserHomeDir)
	if err != nil {
		return err
	}
	st, err := store.Open(dir, processID())
	if err != nil {
		return fmt.Errorf("opening the session store: %w", err)
	}
	defer st.Close()

	// A broken stdout must reach the writer as EPIPE so shutdown can release
	// the session leases. Notify keeps child commands' SIGPIPE behavior intact.
	brokenPipe := make(chan os.Signal, 1)
	signal.Notify(brokenPipe, syscall.SIGPIPE)
	defer signal.Stop(brokenPipe)

	conn := jsonrpc.NewConn(os.Stdin, os.Stdout, log)
	ag := agent.New(agent.Config{
		Info:            acp.Implementation{Name: "acplause", Version: version()},
		DefaultModel:    cfg.DefaultModel,
		ReadConcurrency: cfg.ReadConcurrency,
		MaxRounds:       &cfg.MaxRounds,
		MCPTimeout:      &cfg.MCPTimeout,
		TurnTimeout:     &cfg.TurnTimeout,
		MaxTurnTokens:   cfg.MaxTurnTokens,
		MaxTurnCostUSD:  cfg.MaxTurnCostUSD,
		Tools:           tools.Options{BashTimeout: &cfg.BashTimeout},
		Log:             log,
		Store:           st,
	}, conn, client, client.Models)

	log.Info("serving", "base_url", redactURL(cfg.BaseURL), "data_dir", dir)
	err = conn.Serve(ctx, ag.Methods())
	ag.Shutdown()
	if writeErr := conn.Close(); writeErr != nil {
		return writeErr
	}
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

// redactURL drops the parts of a URL that can carry credentials: userinfo,
// query and fragment.
func redactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "(invalid)"
	}
	u.User, u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment = nil, "", false, "", ""
	return u.String()
}

// processID tells this process's session leases from other processes'.
func processID() string {
	return fmt.Sprintf("%d-%s", os.Getpid(), rand.Text())
}
