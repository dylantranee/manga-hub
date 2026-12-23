// Package httpx holds HTTP helpers shared by every context's Gin handlers.
package httpx

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
)

// Code identifies an error in the envelope and carries its HTTP status, so a
// handler cannot pair them wrongly. Clients branch on the name, so it never
// changes once published; add a code only when a client would act differently
// on it, and list it in docs/CONTRACTS.md.
type Code struct {
	name   string
	status int
}

var (
	CodeInvalidBody            = Code{"invalid_body", http.StatusBadRequest}
	CodeInvalidInput           = Code{"invalid_input", http.StatusBadRequest}
	CodeInvalidArgument        = Code{"invalid_argument", http.StatusBadRequest}
	CodeInvalidStatus          = Code{"invalid_status", http.StatusBadRequest}
	CodeInvalidChapter         = Code{"invalid_chapter", http.StatusBadRequest}
	CodeWebSocketUpgradeFailed = Code{"websocket_upgrade_failed", http.StatusBadRequest}
	CodeInvalidCredentials     = Code{"invalid_credentials", http.StatusUnauthorized}
	CodeUnauthorized           = Code{"unauthorized", http.StatusUnauthorized}
	CodeForbidden              = Code{"forbidden", http.StatusForbidden}
	CodeNotFound               = Code{"not_found", http.StatusNotFound}
	CodeMangaNotFound          = Code{"manga_not_found", http.StatusNotFound}
	CodeEntryNotFound          = Code{"entry_not_found", http.StatusNotFound}
	CodeUsernameTaken          = Code{"username_taken", http.StatusConflict}
	CodeAlreadyInLibrary       = Code{"already_in_library", http.StatusConflict}
	CodeCatalogUnavailable     = Code{"catalog_unavailable", http.StatusServiceUnavailable}
	CodeDiscussionUnavailable  = Code{"discussion_unavailable", http.StatusServiceUnavailable}
	CodeInternal               = Code{"internal", http.StatusInternalServerError}
)

type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Error aborts the request with code's status and the shared error envelope
// {"error":{"code":...,"message":...}} (docs/CONTRACTS.md, HTTP).
func Error(c *gin.Context, code Code, message string) {
	ErrorWithStatus(c, code.status, code, message)
}

// ErrorWithStatus is Error for a status chosen by a library, such as a failed
// WebSocket upgrade. Handlers use Error.
func ErrorWithStatus(c *gin.Context, status int, code Code, message string) {
	c.AbortWithStatusJSON(status, gin.H{"error": errorBody{Code: code.name, Message: message}})
}

// MaxBodyBytes is the largest request body DecodeJSON reads (1 MiB).
const MaxBodyBytes = 1 << 20

// errBody replaces decoder errors, which name Go types, so it is safe to send
// to clients.
var errBody = errors.New("body must be one JSON object with valid field types, at most 1 MiB")

// DecodeJSON decodes exactly one JSON value from the request body into v.
// Trailing data after the value, or a body over MaxBodyBytes, is an error.
// The error text can be shown to clients.
func DecodeJSON(c *gin.Context, v any) error {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, MaxBodyBytes)
	dec := json.NewDecoder(c.Request.Body)
	if err := dec.Decode(v); err != nil {
		return errBody
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errBody
	}
	return nil
}
