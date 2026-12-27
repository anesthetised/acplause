package acp

import (
	"encoding/json"
	"testing"

	"github.com/anesthetised/acplause/internal/jsonrpc"
)

func TestToolContentReplayDecodesOnlySelectedFields(t *testing.T) {
	// Reuse the destination to expose any stale typed or opaque fields.
	var item ToolCallContent
	for _, raw := range []string{
		`{"type":"terminal","terminalId":"t","changes":false,"_meta":null}`,
		`{"type":"content","content":{"type":"text","text":"<ok>"},"terminalId":42}`,
		`{"type":"diff","changes":[{"operation":"copy","path":"/b","oldPath":"/a"}],"content":false}`,
		`{"type":"_widget","changes":42,"content":false,"Type":"terminal","_meta":{"id":9007199254740993}}`,
		`{"type":"session","sessionId":"child"}`,
	} {
		if err := json.Unmarshal([]byte(raw), &item); err != nil {
			t.Fatalf("decoding %s: %v", raw, err)
		}
		got, err := jsonrpc.Marshal(item)
		if err != nil || string(got) != raw {
			t.Fatalf("round trip = %s, %v, want %s", got, err, raw)
		}
	}
	for _, raw := range []string{
		`{"type":42}`,
		`{"type":"terminal","terminalId":42}`,
		`{"type":"content","content":false}`,
		`{"type":"diff","changes":42}`,
	} {
		if err := json.Unmarshal([]byte(raw), &item); err == nil {
			t.Errorf("accepted malformed selected field in %s", raw)
		}
	}
}
