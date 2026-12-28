package llm

import (
	"fmt"
	"strings"
)

// responseLimits bounds decoded provider bodies independently of turn budgets.
// Tests can exercise exact boundaries with smaller limits on their own client.
type responseLimits struct {
	catalog, line, event, stream, arguments int
}

func defaultResponseLimits() responseLimits {
	return responseLimits{
		catalog:   16 << 20,
		line:      16 << 20,
		event:     16 << 20,
		stream:    64 << 20,
		arguments: 8 << 20,
	}
}

func limitError(what string, limit int) *Error {
	size := fmt.Sprintf("%d bytes", limit)
	if limit%(1<<20) == 0 {
		size = fmt.Sprintf("%d MiB", limit>>20)
	}
	return &Error{Kind: KindProtocol, Message: what + " exceeds " + size}
}

func (l responseLimits) appendArguments(b *strings.Builder, delta string) error {
	if len(delta) > l.arguments-b.Len() {
		return limitError("tool call arguments", l.arguments)
	}
	b.WriteString(delta)
	return nil
}
