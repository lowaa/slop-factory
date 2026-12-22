package control

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// Headers the CLI and the daemon exchange.
const (
	// VersionHeader carries each side's build, so a skewed pair can say so
	// instead of failing on a field one of them doesn't know.
	VersionHeader = "X-Slop-Bot-Version"
	// APIVersionHeader carries each side's api.Version: the daemon refuses
	// a request that doesn't carry its own, and the CLI an answer.
	APIVersionHeader = "X-Slop-Bot-API"
	// RPCHeader is on every answer from a daemon that serves the RPCs. An
	// answer without it is from one that predates them, which a client
	// reports as version skew.
	RPCHeader = "X-Slop-Bot-RPC"
	// RequestIDHeader names a request in the daemon's log.
	RequestIDHeader = "X-Request-Id"
	// StreamEndTrailer is set on a stream the daemon ended on purpose: one
	// that ends without it was lost (a restart), and is worth resuming.
	StreamEndTrailer = "X-Slop-Bot-Stream-End"
)

// ErrorBody is a refusal. As JSON it answers a request for anything but an
// RPC: a CLI from before them reads it, and says the builds differ.
type ErrorBody struct {
	Error string `json:"error"`
	// Code is the refusal's stable name (Errors); "" when Connect refused the
	// call itself.
	Code      string `json:"code,omitempty"`
	RequestID string `json:"request_id,omitempty"`
}

// WriteJSON writes v with status.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeRefusal answers r with a refusal, as the kind of call r is expects.
func writeRefusal(w http.ResponseWriter, r *http.Request, ec *ErrorCode, message, requestID string) {
	if isRPC(r) {
		_ = rpcErrors.Write(w, r, rpcError(ec, message, requestID))
		return
	}
	writeError(w, ec, message, requestID)
}

func writeError(w http.ResponseWriter, ec *ErrorCode, message, requestID string) {
	WriteJSON(w, ec.Status, ErrorBody{Error: message, Code: ec.Code, RequestID: requestID})
}

// maxBody bounds a request body by default; a route whose request is larger
// overrides it with api.Route.MaxBody.
const maxBody = 1 << 20

// DecodeJSON reads r's body into v, refusing unknown fields: a client
// sending a field the daemon doesn't know is a version mismatch worth
// hearing about.
func DecodeJSON(r *http.Request, v any) error { return DecodeJSONLimit(r, v, maxBody) }

// DecodeJSONLimit is DecodeJSON with the body bound the route asks for;
// zero keeps the default.
func DecodeJSONLimit(r *http.Request, v any, limit int64) error {
	if limit <= 0 {
		limit = maxBody
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	// A second value is a malformed request, not one to half-read.
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("the request body holds more than one JSON value")
	}
	return nil
}
