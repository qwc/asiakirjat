package handler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
)

// Why reading an upload's form failed. ParseMultipartForm reads the whole
// body, so this is where an upload the client never finished sending shows
// up; it used to be answered "File too large" and not logged at all (#162).
var (
	errUploadAborted   = errors.New("upload aborted: the connection ended before the whole request was received")
	errUploadMalformed = errors.New("malformed upload request")
)

// parseUploadForm reads an upload's multipart form, capped at maxUploadSize.
// On failure it logs why, at warn for the client's side and error for ours,
// and returns the status and message to answer with.
func (h *Handler) parseUploadForm(w http.ResponseWriter, r *http.Request, project string) *deployError {
	h.logger.InfoContext(r.Context(), "upload started", "project", project,
		"http.request.body.bytes", r.ContentLength)

	r.Body = http.MaxBytesReader(w, r.Body, maxUploadSize)
	err := r.ParseMultipartForm(maxUploadSize)
	if err == nil {
		return nil
	}
	derr := classifyUploadError(r.Context(), err)
	h.logStatusError(r.Context(), derr.status, derr.message, derr.err,
		"project", project, "http.request.body.bytes", r.ContentLength)
	return derr
}

func classifyUploadError(ctx context.Context, err error) *deployError {
	var tooLarge *http.MaxBytesError
	var netErr net.Error
	var pathErr *fs.PathError
	switch {
	case errors.As(err, &tooLarge):
		return &deployError{http.StatusRequestEntityTooLarge,
			fmt.Sprintf("File too large (max %d MB)", tooLarge.Limit>>20), err}
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, context.Canceled),
		ctx.Err() != nil, errors.As(err, &netErr):
		// Nobody may be listening for the answer; it is for the log.
		return &deployError{http.StatusBadRequest, "Upload incomplete: the connection ended before the file was received",
			fmt.Errorf("%w: %v", errUploadAborted, err)}
	case errors.As(err, &pathErr):
		// Buffering the upload to a temporary file failed: our disk, not
		// the client's request.
		return &deployError{http.StatusInternalServerError, "Internal Server Error", err}
	}
	return &deployError{http.StatusBadRequest, "Malformed upload request",
		fmt.Errorf("%w: %v", errUploadMalformed, err)}
}
