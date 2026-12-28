package main

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/anesthetised/acplause/internal/llm"
)

func env(kv map[string]string) func(string) string {
	return func(k string) string { return kv[k] }
}

func TestLoadConfig(t *testing.T) {
	cfg, err := loadConfig(env(map[string]string{
		"ACPLAUSE_API_KEY":       "sk-or",
		"ACPLAUSE_DEFAULT_MODEL": "provider/model",
		"ACPLAUSE_MAX_ROUNDS":    "7",
		"ACPLAUSE_BASH_TIMEOUT":  "90s",
		"ACPLAUSE_LOG_LEVEL":     "debug",
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := config{API: llm.APIChat, ReadConcurrency: 1, BaseURL: llm.DefaultBaseURL, APIKey: "sk-or", DefaultModel: "provider/model", MaxRounds: 7, BashTimeout: 90 * time.Second, MCPTimeout: time.Hour, LogLevel: slog.LevelDebug}
	if cfg != want {
		t.Fatalf("got %+v, want %+v", cfg, want)
	}

	cfg, _ = loadConfig(env(map[string]string{"OPENROUTER_API_KEY": "or"}))
	if cfg.APIKey != "" {
		t.Fatalf("only ACPLAUSE_API_KEY sets the key, got %q", cfg.APIKey)
	}
}

func TestLoadConfigErrors(t *testing.T) {
	_, err := loadConfig(env(map[string]string{
		"ACPLAUSE_MAX_ROUNDS":   "-1",
		"ACPLAUSE_BASH_TIMEOUT": "soon",
		"ACPLAUSE_LOG_LEVEL":    "loud",
	}))
	for _, want := range []string{"ACPLAUSE_MAX_ROUNDS", "ACPLAUSE_BASH_TIMEOUT", "ACPLAUSE_LOG_LEVEL"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want an error about %s, got %v", want, err)
		}
	}
}

func TestLoadConfigErrorsOmitValues(t *testing.T) {
	keys := []string{"ACPLAUSE_API", "ACPLAUSE_BASE_URL", "ACPLAUSE_MAX_ROUNDS", "ACPLAUSE_BASH_TIMEOUT", "ACPLAUSE_MCP_TIMEOUT", "ACPLAUSE_LOG_LEVEL"}
	settings := map[string]string{}
	for _, k := range keys {
		settings[k] = "secret-marker"
	}
	_, err := loadConfig(env(settings))
	for _, k := range keys {
		if err == nil || !strings.Contains(err.Error(), k) {
			t.Errorf("want an error about %s, got %v", k, err)
		}
	}
	if err != nil && strings.Contains(err.Error(), "secret-marker") {
		t.Fatalf("error echoes a value: %v", err)
	}
}

func TestLoadConfigAPIURL(t *testing.T) {
	for _, root := range []string{"http://localhost:1234/v1", "http://[::1]:8080/api/v1/", "https://example.test/gateway/api/v1"} {
		cfg, err := loadConfig(env(map[string]string{"ACPLAUSE_BASE_URL": root}))
		if err != nil || cfg.BaseURL != root {
			t.Errorf("API root %q: got %q, %v", root, cfg.BaseURL, err)
		}
	}
	for _, root := range []string{
		"/secret-marker", "ftp://secret-marker/v1", "https://secret-marker:0/v1",
		"https://user:secret-marker@example.test/api", "https://example.test/api?key=secret-marker",
		"https://example.test/api#secret-marker", "http://secret-marker:%xx",
	} {
		_, err := loadConfig(env(map[string]string{"ACPLAUSE_BASE_URL": root}))
		if err == nil || !strings.Contains(err.Error(), "ACPLAUSE_BASE_URL") || strings.Contains(err.Error(), "secret-marker") {
			t.Errorf("invalid API root %q: got %v", root, err)
		}
	}
}

func TestRedactURL(t *testing.T) {
	for raw, want := range map[string]string{
		"https://openrouter.ai/api/v1":                              "https://openrouter.ai/api/v1",
		"https://user:secret-marker@gateway/v1?key=secret-marker#x": "https://gateway/v1",
		"https://secret-marker@gateway/v1?":                         "https://gateway/v1",
		"https://secret-marker:%xx@gateway":                         "(invalid)",
	} {
		if got := redactURL(raw); got != want {
			t.Errorf("redactURL(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestLoadConfigWithoutModel(t *testing.T) {
	if cfg, err := loadConfig(env(nil)); err != nil || cfg.DefaultModel != "" {
		t.Fatalf("unset model default: %q, %v", cfg.DefaultModel, err)
	}
}

func TestTimeouts(t *testing.T) {
	for _, key := range []string{"ACPLAUSE_BASH_TIMEOUT", "ACPLAUSE_MCP_TIMEOUT"} {
		defaultTimeout := time.Hour
		if key == "ACPLAUSE_BASH_TIMEOUT" {
			defaultTimeout = 30 * time.Minute
		}
		for _, tt := range []struct {
			value string
			want  time.Duration
			valid bool
		}{{"", defaultTimeout, true}, {"0", 0, true}, {"0s", 0, true}, {"30m", 30 * time.Minute, true}, {"-1s", 0, false}, {"later", 0, false}} {
			cfg, err := loadConfig(env(map[string]string{key: tt.value}))
			got := cfg.MCPTimeout
			if key == "ACPLAUSE_BASH_TIMEOUT" {
				got = cfg.BashTimeout
			}
			if (err == nil) != tt.valid || tt.valid && got != tt.want {
				t.Errorf("%s=%q: timeout=%v err=%v", key, tt.value, got, err)
			}
		}
	}
}

func TestMaxRounds(t *testing.T) {
	for _, tt := range []struct {
		value string
		want  int
		valid bool
	}{{"", 200, true}, {"0", 0, true}, {"7", 7, true}, {"-1", 0, false}, {"many", 0, false}} {
		cfg, err := loadConfig(env(map[string]string{"ACPLAUSE_MAX_ROUNDS": tt.value}))
		if (err == nil) != tt.valid || tt.valid && cfg.MaxRounds != tt.want {
			t.Errorf("%q: maxRounds=%d err=%v", tt.value, cfg.MaxRounds, err)
		}
	}
}

func TestLoadConfigAPI(t *testing.T) {
	for _, want := range []llm.API{llm.APIChat, llm.APIResponses} {
		cfg, err := loadConfig(env(map[string]string{"ACPLAUSE_API": string(want)}))
		if err != nil || cfg.API != want {
			t.Errorf("API = %q, %v; want %q", cfg.API, err, want)
		}
	}
}
