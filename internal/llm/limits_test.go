package llm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"
)

func requireLimit(t *testing.T, err error, subject string) {
	t.Helper()
	e, ok := errors.AsType[*Error](err)
	if !ok || e.Kind != KindProtocol || e.Retryable() || !strings.Contains(e.Message, subject+" exceeds ") {
		t.Fatalf("want non-retryable %s limit, got %v", subject, err)
	}
}

func TestModelCatalogLimit(t *testing.T) {
	const catalog = `{"data":[{"id":"model"}]}`
	var requests atomic.Int32
	c := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		fmt.Fprint(w, catalog+" ")
	})
	c.limits.catalog = len(catalog) + 1
	if models, err := c.Models(t.Context()); err != nil || len(models) != 1 || models[0].ID != "model" {
		t.Fatalf("catalog at limit: %v, %v", models, err)
	}
	// The first JSON value fits, but the body has an extra byte.
	c.limits.catalog--
	models, err := c.Models(t.Context())
	requireLimit(t, err, "model catalog")
	if models != nil || requests.Load() != 2 {
		t.Fatalf("got partial catalog or retry: %v, %d requests", models, requests.Load())
	}
}

func TestSSEBoundaries(t *testing.T) {
	const multiline = "data:a\r\ndata:b"
	for _, tc := range []struct {
		name, input   string
		line, event   int
		want, failure string
	}{
		{"CRLF", "data:a\r\n\r\n", 6, 6, "a", ""},
		{"EOF", "data:a", 6, 6, "a", ""},
		{"long line", "data:ab\n\n", 6, 7, "", "SSE line"},
		{"unterminated", "data:ab", 6, 7, "", "SSE line"},
		{"multiline", multiline + "\r\n\r\n", 6, len(multiline), "a\nb", ""},
		{"event", multiline, 6, len(multiline) - 1, "", "SSE event"},
		{"comment", ":xyz\ndata:a", 6, 10, "", "SSE event"},
		{"ignored field", "id:1\ndata:a", 6, 10, "", "SSE event"},
		{"blank resets", ":xyz\n\ndata:a\n", 6, 6, "a", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := defaultResponseLimits()
			l.line, l.event = tc.line, tc.event
			r := newSSEReader(iotest.OneByteReader(strings.NewReader(tc.input)), l)
			got, err := r.Next()
			if string(got) != tc.want {
				t.Fatalf("event = %q, want %q", got, tc.want)
			}
			if tc.failure != "" {
				requireLimit(t, err, tc.failure)
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSSELongLineStopsBeforeNextRead(t *testing.T) {
	l := defaultResponseLimits()
	l.line = 8192
	line := "data:" + strings.Repeat("a", l.line-5)
	r := newSSEReader(strings.NewReader(line+"\r\n\r\n"), l)
	if got, err := r.Next(); err != nil || string(got) != line[5:] {
		t.Fatalf("line at limit: %d bytes, %v", len(got), err)
	}
	// No newline or EOF. Waiting for the next byte could cause an idle timeout.
	r = newSSEReader(io.MultiReader(strings.NewReader(line+"b"), iotest.ErrReader(errors.New("read past limit"))), l)
	_, err := r.Next()
	requireLimit(t, err, "SSE line")
}

func TestStreamLimitCountsKeepalivesAndTerminal(t *testing.T) {
	for _, api := range []API{APIChat, APIResponses} {
		t.Run(string(api), func(t *testing.T) {
			terminal := data("[DONE]")
			if api == APIResponses {
				terminal = data(`{"type":"response.completed","response":{}}`)
			}
			body := strings.Repeat(": ping\n\n", 4) + terminal
			var requests atomic.Int32
			c := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				sse(w, body+"ignored after terminal")
			})
			c.api, c.limits.stream = api, len(body)
			if result, _, err := collect(t, c); err != nil || result == nil {
				t.Fatalf("at limit: %+v, %v", result, err)
			}
			c.limits.stream--
			result, deltas, err := collect(t, c)
			requireLimit(t, err, "response stream")
			if result != nil || len(deltas) != 0 || requests.Load() != 2 {
				t.Fatalf("got partial result or retry: %+v, %v, %d requests", result, deltas, requests.Load())
			}
		})
	}
}

func TestOversizedOpenResponseClosed(t *testing.T) {
	for _, path := range []string{"/models", "/chat/completions", "/responses"} {
		t.Run(path, func(t *testing.T) {
			closed := make(chan struct{})
			c := serve(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				sse(w, "12345") // no line ending or EOF
				<-r.Context().Done()
				close(closed)
			})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			c.limits.catalog, c.limits.line = 4, 4
			if path == "/models" {
				_, err := c.Models(ctx)
				requireLimit(t, err, "model catalog")
			} else {
				if path == "/responses" {
					c.api = APIResponses
				}
				_, err := c.Chat(ctx, Request{}, func(Delta) {})
				requireLimit(t, err, "SSE line")
			}
			select {
			case <-closed:
			case <-ctx.Done():
				t.Fatal("provider connection left open")
			}
		})
	}
}

func TestCancellationWinsOverStreamLimit(t *testing.T) {
	c := New(Config{})
	c.limits.line = 4
	for _, read := range []func(context.Context, io.Reader, func(Delta)) (*Completion, error){c.readStream, c.readResponsesStream} {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if result, err := read(ctx, strings.NewReader("12345"), func(Delta) {}); result != nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled stream: %+v, %v", result, err)
		}
	}
}

func TestChatArgumentLimitPerCall(t *testing.T) {
	c := New(Config{})
	c.limits.arguments = 2
	stream := data(`{"choices":[{"delta":{"tool_calls":[{"id":"a","function":{"arguments":"{"}}]}}]}`) +
		data(`{"choices":[{"delta":{"tool_calls":[{"function":{"arguments":"}"}},{"id":"b","function":{"arguments":"[]"}}]}}]}`)
	result, err := c.readStream(t.Context(), strings.NewReader(stream+data("[DONE]")), func(Delta) {})
	if err != nil || len(result.ToolCalls) != 2 || result.ToolCalls[0].Function.Arguments != "{}" || result.ToolCalls[1].Function.Arguments != "[]" {
		t.Fatalf("reused index at limit: %+v, %v", result, err)
	}
	for _, over := range []string{
		stream + data(`{"choices":[{"delta":{"tool_calls":[{"function":{"arguments":" "}}]}}]}`),
		data(`{"choices":[{"delta":{"tool_calls":[{"function":{"arguments":"\u20ac"}}]}}]}`),
	} {
		result, err := c.readStream(t.Context(), strings.NewReader(over), func(Delta) {})
		requireLimit(t, err, "tool call arguments")
		if result != nil {
			t.Fatalf("partial result: %+v", result)
		}
	}
}

func TestResponsesArgumentLimit(t *testing.T) {
	c := New(Config{})
	c.limits.arguments = 2
	const (
		delta    = `{"type":"response.function_call_arguments.delta","delta":"{}"}`
		done     = `{"type":"response.function_call_arguments.done","arguments":"{}"}`
		item     = `{"type":"function_call","call_id":"c","name":"read","arguments":"{}"}`
		added    = `{"type":"response.output_item.added","item":` + item + `}`
		finished = `{"type":"response.output_item.done","item":` + item + `}`
		terminal = `{"type":"response.completed","response":{"output":[` + item + `]}}`
	)
	body := responsesEvents(added, delta, done, finished, terminal)
	result, err := c.readResponsesStream(t.Context(), body, func(Delta) {})
	if err != nil || len(result.ToolCalls) != 1 || result.ToolCalls[0].Function.Arguments != "{}" {
		t.Fatalf("repeated snapshots at limit: %+v, %v", result, err)
	}
	over := func(event string) string { return strings.Replace(event, `"{}"`, `"{} "`, 1) }
	for name, events := range map[string][]string{
		"deltas":             {delta, `{"type":"response.function_call_arguments.delta","delta":" "}`},
		"arguments done":     {over(done)},
		"added":              {over(added)},
		"finished":           {over(finished)},
		"terminal":           {over(terminal)},
		"duplicate terminal": {finished, over(terminal)},
		"incomplete":         {`{"type":"response.incomplete","response":{"incomplete_details":{"reason":"max_output_tokens"},"output":[` + over(item) + `]}}`},
	} {
		t.Run(name, func(t *testing.T) {
			result, err := c.readResponsesStream(t.Context(), responsesEvents(events...), func(Delta) {})
			requireLimit(t, err, "tool call arguments")
			if result != nil {
				t.Fatalf("partial result: %+v", result)
			}
		})
	}
}
