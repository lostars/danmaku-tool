package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/go-playground/form/v4"

	"danmaku-tool/internal/utils"
)

const MaxRequestBodyBytes = 1 << 20 // 1MB

type bodyCtxKey struct{}

// WithRequestBody stores a pre-read request body in ctx so downstream middlewares avoid re-reading.
func WithRequestBody(ctx context.Context, body []byte) context.Context {
	return context.WithValue(ctx, bodyCtxKey{}, body)
}

// RequestBodyFromContext retrieves a pre-read request body if present.
func RequestBodyFromContext(ctx context.Context) ([]byte, bool) {
	body, ok := ctx.Value(bodyCtxKey{}).([]byte)
	return body, ok
}

type ErrBadRequest struct {
	Message string
}

func (e ErrBadRequest) Error() string {
	return e.Message
}

func ErrBadRequestOf(format string, a ...any) error {
	return ErrBadRequest{Message: fmt.Sprintf(format, a...)}
}

func IsBadRequest(err error) bool {
	var errBadRequest ErrBadRequest
	return errors.As(err, &errBadRequest)
}

type StatusRecorder struct {
	http.ResponseWriter
	WroteHeader bool
	Status      int
}

func (r *StatusRecorder) WriteHeader(status int) {
	if !r.WroteHeader {
		r.WroteHeader = true
		r.Status = status
		r.ResponseWriter.WriteHeader(status)
	}
}

func (r *StatusRecorder) Write(b []byte) (int, error) {
	if !r.WroteHeader {
		r.WriteHeader(http.StatusOK)
	}
	return r.ResponseWriter.Write(b)
}

func (r *StatusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

var Decoder = form.NewDecoder()

func ErrResponseJSON(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	if IsBadRequest(err) {
		status = http.StatusBadRequest
	}
	result := map[string]any{"status": status, "message": err.Error()}
	ResponseJSON(w, status, result)
}

func ResponseJSON(w http.ResponseWriter, status int, result any) {
	data, err := json.Marshal(result)
	if err != nil {
		utils.ErrorLog("base", err.Error())
		http.Error(w, fmt.Sprintf("encode json error: %s", err), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if _, err := w.Write(data); err != nil {
		utils.ErrorLog("base", err.Error())
	}
}

func DecodeJSONBody(r *http.Request, target any) error {
	defer utils.SafeClose(r.Body)
	contentType := r.Header.Get("Content-Type")
	if !strings.Contains(contentType, "application/json") {
		return errors.New("content type must be application/json")
	}

	if err := json.NewDecoder(io.LimitReader(r.Body, MaxRequestBodyBytes)).Decode(target); err != nil {
		return fmt.Errorf("json decode error: %w", err)
	}

	return nil
}
