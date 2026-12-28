package e2e

import (
	"io"
	"strings"
	"testing"
)

// Echo and replay carry the same user_message. Feed their wire frames
// directly to the validating reader so the large fixture stays out of
// SQLite and the model context.
func TestReaderLargeUserMessageEchoAndReplay(t *testing.T) {
	v, err := loadValidator()
	if err != nil {
		t.Fatal(err)
	}
	// The text alone fills the old 16 MiB scanner buffer.
	user := `{"sessionId":"s","update":{"sessionUpdate":"user_message","messageId":"m","content":[{"type":"text","text":"` +
		strings.Repeat("x", 16<<20) + `"}]}}`
	const complete = `{"sessionId":"s","update":{"sessionUpdate":"replay_complete"}}`
	frame := func(params string) io.Reader {
		return io.MultiReader(
			strings.NewReader(`{"jsonrpc":"2.0","method":"session/update","params":`),
			strings.NewReader(params),
			strings.NewReader("}\n"),
		)
	}
	a := &agent{out: make(chan *message, 3)}
	if err := a.read(io.MultiReader(frame(user), frame(user), frame(complete)), v); err != nil {
		t.Fatal(err)
	}
	if len(a.out) != 3 {
		t.Fatalf("reader delivered %d frames, want 3", len(a.out))
	}
	for i, want := range []string{user, user, complete} {
		m := <-a.out
		if m.seq != i+1 || m.Method != "session/update" || string(m.Params) != want {
			t.Fatalf("reader changed frame %d (method %q, %d bytes of params)", i+1, m.Method, len(m.Params))
		}
	}
}
