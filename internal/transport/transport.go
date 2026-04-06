package transport

import "context"

// ReadResult is a single message read from the transport, or an error.
type ReadResult struct {
	Data map[string]any
	Err  error
}

// Transport is the low-level I/O interface to the Claude Code CLI process.
type Transport interface {
	// Connect starts the underlying process / connection.
	Connect(ctx context.Context) error

	// Write sends a newline-terminated JSON string to the CLI's stdin.
	Write(data string) error

	// ReadMessages returns a channel that emits parsed JSON messages from
	// the CLI's stdout. The channel is closed when the stream ends.
	ReadMessages(ctx context.Context) <-chan ReadResult

	// EndInput closes the CLI's stdin (EOF), signalling no more input.
	EndInput() error

	// Close terminates the transport and cleans up resources.
	Close() error

	// IsReady reports whether the transport is ready for writing.
	IsReady() bool
}
