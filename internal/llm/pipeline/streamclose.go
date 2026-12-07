package pipeline

import (
	"io"
	"sync"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
)

// bodyClosingStream ties the lifetime of an upstream response body to the
// lifetime of the frame stream decoded from it.
//
// A streaming exchange holds a pooled connection and a provider concurrency
// slot for as long as the client keeps reading — minutes, for a long
// generation. The transport releases the slot when the body is closed, and
// closing the body is the only way to return the connection to the pool.
// Decoders read the body lazily and never close it themselves, so without
// this binding the slot is never given back and a provider configured with
// any concurrency limit eventually refuses every request.
type bodyClosingStream struct {
	codec.FrameStream
	body io.Closer
	once sync.Once
	err  error
}

// Close closes the upstream body exactly once. Callers may reach the stream
// from more than one path (the transfer itself, an error path, a deferred
// cleanup), and a second close on a pooled body is a spurious error.
func (s *bodyClosingStream) Close() error {
	s.once.Do(func() {
		s.err = s.body.Close()
	})
	return s.err
}
