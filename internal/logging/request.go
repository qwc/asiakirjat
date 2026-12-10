package logging

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
)

// RequestIDKey is the log field carrying the request ID: the ECS name, so
// the request log line and every line logged while serving that request can
// be joined on it in Kibana.
const RequestIDKey = "http.request.id"

// Request is what the request log knows about one request while it is being
// served. The request log middleware puts it in the context; authentication
// fills in the user once it knows who is asking.
type Request struct {
	ID   string
	User string
}

type requestKey struct{}

// WithRequest returns ctx carrying req.
func WithRequest(ctx context.Context, req *Request) context.Context {
	return context.WithValue(ctx, requestKey{}, req)
}

// RequestFrom returns the request ctx carries, or nil outside a request.
func RequestFrom(ctx context.Context) *Request {
	req, _ := ctx.Value(requestKey{}).(*Request)
	return req
}

// SetUser records who the request is from, for the request log line.
// Outside a request it does nothing.
func SetUser(ctx context.Context, username string) {
	if req := RequestFrom(ctx); req != nil {
		req.User = username
	}
}

// NewRequestID returns a random request ID.
func NewRequestID() string {
	b := make([]byte, 12)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// ValidRequestID reports whether an incoming X-Request-ID may be reused:
// short, and only characters that cannot break a log line or a header.
func ValidRequestID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, c := range id {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_', c == '.':
		default:
			return false
		}
	}
	return true
}

// contextHandler adds the request ID to every record logged with a context
// that carries one (logger.InfoContext(ctx, ...) and friends).
type contextHandler struct{ slog.Handler }

func (h contextHandler) Handle(ctx context.Context, r slog.Record) error {
	if req := RequestFrom(ctx); req != nil && req.ID != "" {
		r.AddAttrs(slog.String(RequestIDKey, req.ID))
	}
	return h.Handler.Handle(ctx, r)
}

func (h contextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return contextHandler{h.Handler.WithAttrs(attrs)}
}

func (h contextHandler) WithGroup(name string) slog.Handler {
	return contextHandler{h.Handler.WithGroup(name)}
}
