// Package httpx holds HTTP helpers shared by every context's Gin handlers.
package httpx

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
)

type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Error aborts the request with the shared error envelope
// {"error":{"code":...,"message":...}} (docs/CONTRACTS.md, HTTP).
func Error(c *gin.Context, status int, code, message string) {
	c.AbortWithStatusJSON(status, gin.H{"error": errorBody{Code: code, Message: message}})
}

// MaxBodyBytes is the largest request body DecodeJSON reads (1 MiB).
const MaxBodyBytes = 1 << 20

// DecodeJSON decodes exactly one JSON value from the request body into v.
// Trailing data after the value, or a body over MaxBodyBytes, is an error.
func DecodeJSON(c *gin.Context, v any) error {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, MaxBodyBytes)
	dec := json.NewDecoder(c.Request.Body)
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("invalid JSON body: unexpected data after the object")
	}
	return nil
}
