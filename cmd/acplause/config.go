package main

import (
	"cmp"
	"errors"
	"log/slog"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/anesthetised/acplause/internal/agent"
	"github.com/anesthetised/acplause/internal/llm"
	"github.com/anesthetised/acplause/internal/tools"
)

// config is read from the environment.
type config struct {
	API             llm.API
	BaseURL         string
	APIKey          string
	DefaultModel    string
	ReadConcurrency int
	MaxRounds       int
	BashTimeout     time.Duration
	MCPTimeout      time.Duration
	TurnTimeout     time.Duration
	IdleTimeout     *time.Duration // nil preserves the separate header and stream defaults
	MaxTurnTokens   uint64
	MaxTurnCostUSD  float64
	LogLevel        slog.Level
	DataDir         string // "" selects ~/.acplause
}

const apiURLRequirement = "use an absolute HTTP(S) API root with a host and no userinfo, query or fragment"

// doctor reports the API URL check separately, even when other settings fail.
var errInvalidAPIURL = errors.New("ACPLAUSE_BASE_URL: " + apiURLRequirement)

func loadConfig(getenv func(string) string) (config, error) {
	cfg := config{
		API:             cmp.Or(llm.API(getenv("ACPLAUSE_API")), llm.APIChat),
		BaseURL:         cmp.Or(getenv("ACPLAUSE_BASE_URL"), llm.DefaultBaseURL),
		APIKey:          getenv("ACPLAUSE_API_KEY"),
		DefaultModel:    getenv("ACPLAUSE_DEFAULT_MODEL"),
		DataDir:         getenv("ACPLAUSE_DATA_DIR"),
		ReadConcurrency: 1,
		MaxRounds:       agent.DefaultMaxRounds,
		BashTimeout:     tools.DefaultBashTimeout,
		MCPTimeout:      agent.DefaultMCPTimeout,
	}

	var errs []error
	if cfg.API != llm.APIChat && cfg.API != llm.APIResponses {
		errs = append(errs, errors.New("ACPLAUSE_API: want chat or responses"))
	}
	if !validAPIURL(cfg.BaseURL) {
		errs = append(errs, errInvalidAPIURL)
	}
	if v := getenv("ACPLAUSE_READ_CONCURRENCY"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 8 {
			errs = append(errs, errors.New("ACPLAUSE_READ_CONCURRENCY: want an integer from 1 through 8"))
		} else {
			cfg.ReadConcurrency = n
		}
	}
	if v := getenv("ACPLAUSE_MAX_TURN_TOKENS"); v != "" {
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			errs = append(errs, errors.New("ACPLAUSE_MAX_TURN_TOKENS: want a nonnegative base-10 integer fitting uint64"))
		} else {
			cfg.MaxTurnTokens = n
		}
	}
	if v := getenv("ACPLAUSE_MAX_TURN_COST_USD"); v != "" {
		n, err := strconv.ParseFloat(v, 64)
		// A nonzero value that underflows to 0 would silently disable the limit (ADR 0020).
		underflow := n == 0 && strings.ContainsAny(v, "123456789")
		if err != nil || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) || underflow {
			errs = append(errs, errors.New("ACPLAUSE_MAX_TURN_COST_USD: want a finite nonnegative representable decimal USD value"))
		} else {
			cfg.MaxTurnCostUSD = n
		}
	}
	if v := getenv("ACPLAUSE_TURN_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 {
			errs = append(errs, errors.New("ACPLAUSE_TURN_TIMEOUT: want a nonnegative duration such as 15m"))
		} else {
			cfg.TurnTimeout = d
		}
	}
	if v := getenv("ACPLAUSE_IDLE_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 {
			errs = append(errs, errors.New("ACPLAUSE_IDLE_TIMEOUT: want a nonnegative duration such as 2m"))
		} else {
			cfg.IdleTimeout = &d
		}
	}
	if v := getenv("ACPLAUSE_MCP_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 {
			errs = append(errs, errors.New("ACPLAUSE_MCP_TIMEOUT: want a nonnegative duration such as 1h"))
		} else {
			cfg.MCPTimeout = d
		}
	}
	if v := getenv("ACPLAUSE_MAX_ROUNDS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			errs = append(errs, errors.New("ACPLAUSE_MAX_ROUNDS: want a nonnegative integer"))
		}
		cfg.MaxRounds = n
	}
	if v := getenv("ACPLAUSE_BASH_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 {
			errs = append(errs, errors.New("ACPLAUSE_BASH_TIMEOUT: want a nonnegative duration such as 90s"))
		}
		cfg.BashTimeout = d
	}
	if v := getenv("ACPLAUSE_LOG_LEVEL"); v != "" {
		if err := cfg.LogLevel.UnmarshalText([]byte(v)); err != nil {
			errs = append(errs, errors.New("ACPLAUSE_LOG_LEVEL: want debug, info, warn or error"))
		}
	}
	return cfg, errors.Join(errs...)
}

// The client appends endpoint paths directly to the configured API root.
func validAPIURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return false
		}
	}
	return true
}
