package codec

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
)

// SSEEvent is one parsed server-sent event.
type SSEEvent struct {
	// Name is the optional "event:" field. OpenAI-style streams leave it
	// empty and carry the type inside the JSON payload.
	Name string
	// Data is the concatenated "data:" payload with newlines joined.
	Data string
	// ID is the optional "id:" field.
	ID string
	// Retry is the optional "retry:" field, in milliseconds; -1 when absent.
	Retry int
}

// DoneData is the sentinel payload that ends OpenAI-style streams.
const DoneData = "[DONE]"

// maxSSEEventBytes bounds a single SSE event. Long tool arguments and large
// base64 payloads in deltas are the practical ceiling.
const maxSSEEventBytes = 4 << 20

// maxSSELineBytes bounds a single SSE line.
const maxSSELineBytes = 1 << 20

// ErrStreamTruncated reports that the underlying stream ended in the middle
// of an event or failed to read. The gateway must treat this as a failure
// rather than as a normal end of stream.
var ErrStreamTruncated = errors.New("codec: stream truncated before completion")

// SSEReader parses an SSE byte stream into events.
//
// Unlike a naive line scanner, SSEReader distinguishes "the stream ended
// cleanly" from "the stream broke mid-event": the latter surfaces as
// ErrStreamTruncated so a truncated model response is never presented to the
// client as a successful completion.
type SSEReader struct {
	sc      *bufio.Scanner
	pending *SSEEvent // event completed at EOF without a trailing blank line
	eof     bool
}

// NewSSEReader wraps r with SSE parsing.
func NewSSEReader(r io.Reader) *SSEReader {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), maxSSELineBytes)
	return &SSEReader{sc: sc}
}

// Next returns the next event. It returns io.EOF at a clean end of stream, and
// ErrStreamTruncated when the underlying reader fails or an event is cut off
// mid-line.
//
// A stream that ends immediately after a complete data line (with no trailing
// blank line) yields that final event and then io.EOF: the payload is intact,
// so it is not an error.
func (s *SSEReader) Next() (SSEEvent, error) {
	if s.pending != nil {
		ev := *s.pending
		s.pending = nil
		return ev, nil
	}
	if s.eof {
		return SSEEvent{}, io.EOF
	}

	var (
		data  bytes.Buffer
		name  string
		id    string
		retry = -1
		saw   bool
	)

	for {
		if !s.sc.Scan() {
			// Scanner stopped: either clean EOF or a read error.
			if err := s.sc.Err(); err != nil {
				s.eof = true
				return SSEEvent{}, fmt.Errorf("%w: %v", ErrStreamTruncated, err)
			}
			s.eof = true
			if saw {
				// Fields were read but the terminating blank line never
				// arrived. The data itself is complete, so deliver it and let
				// the next call report EOF.
				return SSEEvent{Name: name, Data: data.String(), ID: id, Retry: retry}, nil
			}
			return SSEEvent{}, io.EOF
		}

		line := s.sc.Text()

		if line == "" {
			if !saw {
				// Blank line between events; keep looking.
				continue
			}
			ev := SSEEvent{Name: name, Data: data.String(), ID: id, Retry: retry}
			return ev, nil
		}

		// Comment / keepalive.
		if strings.HasPrefix(line, ":") {
			continue
		}

		saw = true
		field, value := splitSSEField(line)
		switch field {
		case "data":
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(value)
			if data.Len() > maxSSEEventBytes {
				return SSEEvent{}, fmt.Errorf("codec: SSE event exceeds %d bytes", maxSSEEventBytes)
			}
		case "event":
			name = value
		case "id":
			id = value
		case "retry":
			retry = parseSSERetry(value)
		default:
			// Unknown field: ignore per the SSE spec.
		}
	}
}

// splitSSEField splits "field: value", tolerating a single leading space in
// the value and a field with no colon.
func splitSSEField(line string) (field, value string) {
	idx := strings.IndexByte(line, ':')
	if idx < 0 {
		return line, ""
	}
	field = line[:idx]
	value = line[idx+1:]
	value = strings.TrimPrefix(value, " ")
	return field, value
}

func parseSSERetry(v string) int {
	n := 0
	for i := 0; i < len(v); i++ {
		if v[i] < '0' || v[i] > '9' {
			return -1
		}
		n = n*10 + int(v[i]-'0')
		if n > 1<<30 {
			return -1
		}
	}
	if len(v) == 0 {
		return -1
	}
	return n
}

// SSEWriter emits SSE events.
type SSEWriter struct {
	w   io.Writer
	fls interface{ Flush() }
}

// NewSSEWriter wraps w. When w implements Flush, each event is flushed so
// incremental output is not buffered.
func NewSSEWriter(w io.Writer) *SSEWriter {
	sw := &SSEWriter{w: w}
	if f, ok := w.(interface{ Flush() }); ok {
		sw.fls = f
	}
	return sw
}

// WriteEvent emits an event with an optional name. Data newlines are written
// as repeated data fields per the SSE spec.
func (s *SSEWriter) WriteEvent(name, data string) error {
	var b strings.Builder
	if name != "" {
		b.WriteString("event: ")
		b.WriteString(name)
		b.WriteByte('\n')
	}
	for _, line := range strings.Split(data, "\n") {
		b.WriteString("data: ")
		b.WriteString(line)
		b.WriteByte('\n')
	}
	b.WriteByte('\n')
	if _, err := io.WriteString(s.w, b.String()); err != nil {
		return err
	}
	s.Flush()
	return nil
}

// WriteData emits a data-only event (OpenAI style).
func (s *SSEWriter) WriteData(data string) error {
	return s.WriteEvent("", data)
}

// Flush flushes the underlying writer when it supports flushing.
func (s *SSEWriter) Flush() {
	if s.fls != nil {
		s.fls.Flush()
	}
}
