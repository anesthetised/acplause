package llm

import (
	"cmp"
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func withIdle(c *Client, d time.Duration) *Client {
	c.headerTimeout, c.streamIdleTimeout = d, d
	return c
}

func TestChatTimesOutOnAStalledStream(t *testing.T) {
	var calls atomic.Int32
	c := withIdle(serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // lets the server notice the client leaving
		calls.Add(1)
		sse(w, data(`{"choices":[{"delta":{"content":"par"}}]}`))
		<-r.Context().Done()
	}), 50*time.Millisecond)
	start := time.Now()
	_, deltas, err := collect(t, c)
	e, ok := errors.AsType[*Error](err)
	if !ok || e.Kind != KindTimeout {
		t.Fatalf("got %v, want a timeout *Error", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("took %s", elapsed)
	}
	if len(deltas) != 1 || calls.Load() != 1 {
		t.Fatalf("deltas=%v calls=%d: a started stream must not be replayed", deltas, calls.Load())
	}
}

func TestChatKeepalivesCountAsActivity(t *testing.T) {
	c := withIdle(serve(t, func(w http.ResponseWriter, _ *http.Request) {
		for range 8 {
			sse(w, ": OPENROUTER PROCESSING\n\n")
			time.Sleep(20 * time.Millisecond)
		}
		sse(w, data(`{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`), data(`[DONE]`))
	}), 100*time.Millisecond)
	comp, _, err := collect(t, c)
	if err != nil || comp.Content != "ok" {
		t.Fatalf("got %+v, %v", comp, err)
	}
}

func TestChatRetriesWhenNoHeadersArrive(t *testing.T) {
	var calls atomic.Int32
	c := withIdle(serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if calls.Add(1) == 1 {
			<-r.Context().Done()
			return
		}
		sse(w, data(`{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`), data(`[DONE]`))
	}), 50*time.Millisecond)
	comp, _, err := collect(t, c)
	if err != nil || comp.Content != "ok" || calls.Load() != 2 {
		t.Fatalf("got %+v, %v after %d calls", comp, err, calls.Load())
	}
}

func TestChatReportsTimeoutWhenHeadersNeverArrive(t *testing.T) {
	var calls atomic.Int32
	c := withIdle(serve(t, func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		calls.Add(1)
		<-r.Context().Done()
	}), 20*time.Millisecond)
	_, _, err := collect(t, c)
	if e, ok := errors.AsType[*Error](err); !ok || e.Kind != KindTimeout || calls.Load() != 4 {
		t.Fatalf("got %v after %d calls, want a timeout after 4", err, calls.Load())
	}
}

func TestModelsTimeOutWhileDecoding(t *testing.T) {
	c := withIdle(serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[`))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}), 50*time.Millisecond)
	_, err := c.Models(context.Background())
	if e, ok := errors.AsType[*Error](err); !ok || e.Kind != KindTimeout {
		t.Fatalf("got %v, want a timeout *Error", err)
	}
}

func TestIdleTimeoutConfig(t *testing.T) {
	if c := New(Config{}); c.headerTimeout != 2*time.Minute || c.streamIdleTimeout != 5*time.Minute {
		t.Fatalf("defaults: headers %s, stream %s", c.headerTimeout, c.streamIdleTimeout)
	}
	for _, d := range []time.Duration{3 * time.Second, 0} {
		if c := New(Config{IdleTimeout: &d}); c.headerTimeout != cmp.Or(d, math.MaxInt64) || c.streamIdleTimeout != c.headerTimeout {
			t.Errorf("%s: got headers %s, stream %s", d, c.headerTimeout, c.streamIdleTimeout)
		}
	}
}

// delayedStream runs entirely on synctest's clock. Each pipe write makes a
// separate read available, so the client sees the gaps between SSE events.
type delayedStream struct {
	headers, first, gap time.Duration
}

func (d delayedStream) RoundTrip(req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	wait := func(delay time.Duration) bool {
		select {
		case <-time.After(delay):
			return true
		case <-req.Context().Done():
			return false
		}
	}
	if !wait(d.headers) {
		return nil, req.Context().Err()
	}
	first, last := data(`{"choices":[{"delta":{"reasoning":"thinking"}}]}`), data("[DONE]")
	if req.URL.Path == "/responses" {
		first = data(`{"type":"response.reasoning_summary_text.delta","delta":"thinking"}`)
		last = data(`{"type":"response.completed","response":{}}`)
	}
	r, w := io.Pipe()
	context.AfterFunc(req.Context(), func() { r.CloseWithError(req.Context().Err()) })
	go func() {
		defer func() { w.CloseWithError(req.Context().Err()) }()
		if !wait(d.first) {
			return
		}
		if _, err := io.WriteString(w, first); err != nil {
			return
		}
		if wait(d.gap) {
			io.WriteString(w, last)
		}
	}()
	return &http.Response{StatusCode: http.StatusOK, Body: r}, nil
}

func TestStreamIdleIntervals(t *testing.T) {
	for _, tc := range []struct {
		name    string
		api     API
		timeout *time.Duration
		stream  delayedStream
		consume time.Duration
	}{
		{"late headers", APIChat, new(2 * time.Minute), delayedStream{headers: 90 * time.Second, first: time.Minute}, 0},
		{"slow reasoning", APIChat, nil, delayedStream{gap: 3 * time.Minute}, 0},
		{"slow first event", APIResponses, nil, delayedStream{headers: time.Minute, first: 4*time.Minute + time.Second}, 0},
		{"slow consumer", APIResponses, new(time.Minute), delayedStream{}, 2 * time.Minute},
		{"disabled", APIChat, new(time.Duration), delayedStream{headers: 3 * time.Minute, gap: 6 * time.Minute}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := New(Config{
					BaseURL: "https://example.test", API: tc.api, IdleTimeout: tc.timeout,
					HTTPClient: &http.Client{Transport: tc.stream},
				})
				comp, err := c.Chat(t.Context(), Request{Model: "m"}, func(Delta) { time.Sleep(tc.consume) })
				if err != nil || comp.Reasoning != "thinking" {
					t.Fatalf("got %+v, %v", comp, err)
				}
			})
		})
	}
}

func TestDefaultStreamStillTimesOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := New(Config{HTTPClient: &http.Client{Transport: delayedStream{headers: time.Minute, gap: 6 * time.Minute}}})
		start := time.Now()
		_, deltas, err := collect(t, c)
		e, ok := errors.AsType[*Error](err)
		if !ok || e.Kind != KindTimeout || len(deltas) != 1 || time.Since(start) != 6*time.Minute {
			t.Fatalf("got %v after %v, deltas %v", err, time.Since(start), deltas)
		}
	})
}
