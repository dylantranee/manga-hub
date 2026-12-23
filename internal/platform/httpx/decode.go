package httpx

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
)

// MaxBodyBytes is the largest request body DecodeJSON reads (1 MiB).
const MaxBodyBytes = 1 << 20

// errInvalidJSON replaces decoder errors, which name Go types, so it is safe
// to send to clients.
var errInvalidJSON = errors.New("body must be one JSON object with valid field types, at most 1 MiB")

// DecodeJSON decodes exactly one JSON value from the request body into v.
// Trailing data after the value, or a body over MaxBodyBytes, is an error.
// The error text can be shown to clients.
func DecodeJSON(c *gin.Context, v any) error {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, MaxBodyBytes)
	dec := json.NewDecoder(c.Request.Body)
	if err := dec.Decode(v); err != nil {
		return errInvalidJSON
	}
	// Anything but EOF means there is data after the first value.
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errInvalidJSON
	}
	return nil
}
