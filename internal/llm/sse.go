package llm

import (
	"bufio"
	"bytes"
	"io"
)

// sseReader yields the data of each server-sent event. Comments and other
// fields count toward the limits even when they produce no data.
type sseReader struct {
	lines   *bufio.Scanner
	limits  responseLimits
	scanned int // prefix of the current line already searched for LF
	read    int // bytes through the previous line, including delimiters
	event   int // bytes since the last blank line
}

func newSSEReader(r io.Reader, limits responseLimits) *sseReader {
	// Bound read-ahead but charge only bytes consumed through the terminal
	// event. A successful stream need not close the HTTP connection.
	lines := bufio.NewScanner(io.LimitReader(r, int64(limits.stream)+1))
	s := &sseReader{lines: lines, limits: limits}
	lines.Buffer(make([]byte, 4096), limits.line+2) // allow a final CRLF
	lines.Split(s.splitLine)
	return s
}

// splitLine checks even an unfinished line on each read. Exclude the final
// line ending from both limits, counting separators inside a multiline event.
func (s *sseReader) splitLine(data []byte, atEOF bool) (int, []byte, error) {
	if len(data) == 0 {
		return 0, nil, nil
	}
	i := bytes.IndexByte(data[s.scanned:], '\n')
	n := len(data)
	if i >= 0 {
		n = s.scanned + i + 1
	}
	line := bytes.TrimSuffix(bytes.TrimSuffix(data[:n], []byte("\n")), []byte("\r"))
	switch {
	case s.read+n > s.limits.stream:
		return 0, nil, limitError("response stream", s.limits.stream)
	case len(line) > s.limits.line:
		return 0, nil, limitError("SSE line", s.limits.line)
	case len(line) > 0 && s.event+len(line) > s.limits.event:
		return 0, nil, limitError("SSE event", s.limits.event)
	case i < 0 && !atEOF:
		s.scanned = n
		return 0, nil, nil
	}
	s.scanned = 0
	s.read += n
	s.event += n
	if len(line) == 0 {
		s.event = 0
	}
	return n, line, nil
}

// Next returns the next event's data, or io.EOF when the stream ends.
func (s *sseReader) Next() ([]byte, error) {
	var data bytes.Buffer
	for s.lines.Scan() {
		line := s.lines.Bytes()
		if len(line) == 0 {
			if data.Len() > 0 {
				return data.Bytes(), nil
			}
			continue
		}
		field, value, _ := bytes.Cut(line, []byte(":"))
		if string(field) == "data" {
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.Write(bytes.TrimPrefix(value, []byte(" ")))
		}
	}
	if err := s.lines.Err(); err != nil {
		return nil, err
	}
	if data.Len() > 0 {
		return data.Bytes(), nil
	}
	return nil, io.EOF
}
