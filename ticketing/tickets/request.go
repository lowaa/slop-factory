package tickets

import "context"

type requestIDKey struct{}

// WithRequestID names the write made with ctx, so that making it again is
// safe: a remote system that has already done the write a request id names
// answers with what it did, rather than do it twice. Without it a client
// can't retry a Create or a Comment whose reply was lost. An id names one
// write: reusing it for another is ErrRequestReused. A system may forget ids
// once they are old; local systems remember them for as long as a machine
// write is kept.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey{}, id)
}

// RequestID is ctx's request id, blank when it has none.
func RequestID(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}
