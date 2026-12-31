package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// maxRequestBody caps request bodies on routes without an entry in [routeBodyLimits].
const maxRequestBody = 64 << 20

// maxPromptBody caps prompts, whose base64 attachments are uncapped in count.
const maxPromptBody = 1 << 30

// routeBodyLimits overrides maxRequestBody per mux pattern.
var routeBodyLimits = map[string]int64{
	"POST /v1/workspaces/{id}/agent": maxPromptBody,
}

// bodyLimitHandler caps request bodies at the limit for the route mux matches; it must wrap the real writer so MaxBytesReader can close the connection.
func bodyLimitHandler(mux *http.ServeMux, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, routeBodyLimit(mux, r))
		}
		next.ServeHTTP(w, r)
	})
}

// routeBodyLimit returns the body limit for the route r matches in mux.
func routeBodyLimit(mux *http.ServeMux, r *http.Request) int64 {
	if _, pattern := mux.Handler(r); pattern != "" {
		if limit, ok := routeBodyLimits[pattern]; ok {
			return limit
		}
	}
	return maxRequestBody
}

// decodeJSON decodes the request body into a T, writing the error response and returning false on failure.
func decodeJSON[T any](c *controllerV1, w http.ResponseWriter, r *http.Request) (T, bool) {
	var v T
	if err := json.NewDecoder(r.Body).Decode(&v); err != nil {
		c.server.logError(r, "Failed to decode request", "error", err)
		jsonDecodeError(w, err)
		return v, false
	}
	return v, true
}

// decodeOptionalJSON is [decodeJSON] but an empty body yields the zero T.
func decodeOptionalJSON[T any](c *controllerV1, w http.ResponseWriter, r *http.Request) (T, bool) {
	var v T
	if r.Body == nil {
		return v, true
	}
	if err := json.NewDecoder(r.Body).Decode(&v); err != nil && !errors.Is(err, io.EOF) {
		c.server.logError(r, "Failed to decode request", "error", err)
		jsonDecodeError(w, err)
		return v, false
	}
	return v, true
}

// jsonDecodeError reports a body decode failure: 413 when over the limit, 400 otherwise.
func jsonDecodeError(w http.ResponseWriter, err error) {
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		jsonError(w, http.StatusRequestEntityTooLarge, "request body is too large")
		return
	}
	jsonError(w, http.StatusBadRequest, "failed to decode request")
}
