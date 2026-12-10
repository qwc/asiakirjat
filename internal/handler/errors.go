package handler

import (
	"context"
	"log/slog"
	"net/http"
)

// userError reports a failure to the user and keeps the cause in the log.
//
// The message is written verbatim, so it must be something safe to show:
// database errors carry table and column names and driver text, and
// filesystem errors carry absolute storage paths. Handlers used to pass
// err.Error() straight into http.Error, which put all of that on screen
// (audit L-4).
//
// logKV are extra slog key/value pairs for the log line — the slug or user id
// that gives the entry context.
func (h *Handler) userError(w http.ResponseWriter, r *http.Request, status int, message string, err error, logKV ...any) {
	h.logStatusError(r.Context(), status, message, err, logKV...)
	http.Error(w, message, status)
}

// jsonUserError is userError for the API: same split between what is shown
// and what is logged, in the shape API clients expect.
func (h *Handler) jsonUserError(w http.ResponseWriter, r *http.Request, status int, message string, err error, logKV ...any) {
	h.logStatusError(r.Context(), status, message, err, logKV...)
	h.jsonError(w, message, status)
}

// logStatusError logs a failed request at the level its status deserves: a
// 4xx is the client's mistake (a bad archive, a refused re-upload) and goes
// to warn; only a 5xx is an error an operator should look at.
func (h *Handler) logStatusError(ctx context.Context, status int, message string, err error, logKV ...any) {
	level := slog.LevelError
	if status < 500 {
		level = slog.LevelWarn
	}
	args := append([]any{"error", err, "http.response.status_code", status}, logKV...)
	h.logger.Log(ctx, level, message, args...)
}
