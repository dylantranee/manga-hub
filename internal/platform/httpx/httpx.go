// Package httpx holds HTTP helpers shared by every context's Gin handlers.
package httpx

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
)

// Code identifies an error in the envelope. Clients branch on it, so a value
// never changes once published; add a code only when a client would act
// differently on it, and list it in docs/CONTRACTS.md.
type Code string

const (
	CodeInvalidBody        Code = "invalid_body"
	CodeInvalidInput       Code = "invalid_input"
	CodeInvalidArgument    Code = "invalid_argument"
	CodeInvalidStatus      Code = "invalid_status"
	CodeInvalidChapter     Code = "invalid_chapter"
	CodeInvalidCredentials Code = "invalid_credentials"
	CodeUnauthorized       Code = "unauthorized"
	CodeForbidden          Code = "forbidden"
	CodeNotFound           Code = "not_found"
	CodeMangaNotFound      Code = "manga_not_found"
	CodeEntryNotFound      Code = "entry_not_found"
	CodeUsernameTaken      Code = "username_taken"
	CodeAlreadyInLibrary   Code = "already_in_library"
	CodeCatalogUnavailable Code = "catalog_unavailable"
	CodeInternal           Code = "internal"
)

type errorBody struct {
	Code    Code   `json:"code"`
	Message string `json:"message"`
}

// Error aborts the request with the shared error envelope
// {"error":{"code":...,"message":...}} (docs/CONTRACTS.md, HTTP).
func Error(c *gin.Context, status int, code Code, message string) {
	c.AbortWithStatusJSON(status, gin.H{"error": errorBody{Code: code, Message: message}})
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
