package handler

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/qwc/asiakirjat/internal/logging"
)

// RequestLog gives each request an ID and logs one line for it once it is
// served: method, path, status, size, duration, client IP, user. The ID comes
// from an incoming X-Request-ID when it is well-formed (a proxy or load
// balancer that set one can then be joined with ours), is echoed back in the
// response header, and is added to every line logged with the request's
// context.
//
// Field names are ECS, the same in every log format, so the ecs format needs
// no further mapping.
//
// Static files and the health check log at debug: they are most of the
// traffic and none of the interest.
func (h *Handler) RequestLog(next http.Handler) http.Handler {
	bp := h.config.RoutePrefix()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		id := r.Header.Get("X-Request-ID")
		if !logging.ValidRequestID(id) {
			id = logging.NewRequestID()
		}
		req := &logging.Request{ID: id}
		r = r.WithContext(logging.WithRequest(r.Context(), req))
		w.Header().Set("X-Request-ID", id)

		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)

		level := slog.LevelInfo
		switch {
		case sw.status >= 500:
			level = slog.LevelWarn
		case strings.HasPrefix(r.URL.Path, bp+"/static/") || strings.HasSuffix(r.URL.Path, "/healthz"):
			level = slog.LevelDebug
		}
		attrs := []slog.Attr{
			slog.String("http.request.method", r.Method),
			slog.String("url.path", r.URL.Path),
			slog.Int("http.response.status_code", sw.statusCode()),
			slog.Int64("http.response.body.bytes", sw.bytes),
			slog.Int64("event.duration", time.Since(start).Nanoseconds()),
			slog.String("client.ip", clientIP(r, h.trustedProxies)),
		}
		if req.User != "" {
			attrs = append(attrs, slog.String("user.name", req.User))
		}
		if ua := r.UserAgent(); ua != "" {
			attrs = append(attrs, slog.String("user_agent.original", ua))
		}
		h.logger.LogAttrs(r.Context(), level, "http request", attrs...)
	})
}

// RecoveryMiddleware recovers from panics and returns 500. It runs inside
// RequestLog, so the panic is logged with the request's ID and the 500 shows
// in the request log.
func RecoveryMiddleware(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if err := recover(); err != nil {
				logger.ErrorContext(r.Context(), "panic recovered", "error", err, "url.path", r.URL.Path)
				http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// statusWriter records the status and size of a response for the request
// log. It passes Flush through, which streaming responses (the doc overlay)
// need, and Unwrap for http.ResponseController.
type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += int64(n)
	return n, err
}

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *statusWriter) statusCode() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}
