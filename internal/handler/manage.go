package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// The management API (#198) lets tools such as Terraform administer an
// instance as code: organizations, projects, access groups and grants. Every
// route sits behind withManageAuth.
//
// Objects are addressed by numeric ID, never by slug or name. A project can be
// renamed, and an identifier that changes with it would make a Terraform
// resource lose track of what it manages.
//
// PUT replaces every settable field, as a declarative tool expects: a field
// left out is cleared, not kept. Unknown fields are refused, so a typo in a
// field name fails the apply instead of being silently ignored.

// defaultManagedBy is what an object created or updated through this API is
// marked with when the request does not say. Terraform sends "terraform".
const defaultManagedBy = "api"

var managedByPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// managedByValue resolves the managed_by field of a request. Every object the
// API writes is marked, so the UI can show it and keep it read-only; handing
// one back is a separate, explicit call.
func managedByValue(v *string) (string, error) {
	if v == nil || *v == "" {
		return defaultManagedBy, nil
	}
	if !managedByPattern.MatchString(*v) {
		return "", errors.New("managed_by must be 1-64 lowercase letters, digits, dots, dashes or underscores, e.g. terraform")
	}
	return *v, nil
}

// decodeManageJSON reads a request body strictly: one JSON object, no
// unknown fields, nothing after it.
func decodeManageJSON(r *http.Request, into any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	if dec.More() {
		return errors.New("invalid JSON body: more than one value")
	}
	return nil
}

func writeManageJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

// pathID reads the {id} path segment.
func pathID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

// retentionDaysValue checks an optional retention period: nil inherits, 0
// keeps everything.
func retentionDaysValue(v *int) error {
	if v != nil && *v < 0 {
		return errors.New("retention_days must be 0 (keep everything), a positive number of days, or null to inherit")
	}
	return nil
}

// optionalPattern turns an empty pattern into nil, which is how the stores
// spell "inherit".
func optionalPattern(v *string) *string {
	if v == nil || strings.TrimSpace(*v) == "" {
		return nil
	}
	p := strings.TrimSpace(*v)
	return &p
}
