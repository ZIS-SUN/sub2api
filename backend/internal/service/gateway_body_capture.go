package service

import (
	"bytes"

	"github.com/gin-gonic/gin"
)

// bodyCapturingWriter wraps gin.ResponseWriter and captures the written body.
type bodyCapturingWriter struct {
	gin.ResponseWriter
	buf *bytes.Buffer
}

func (w *bodyCapturingWriter) Write(b []byte) (int, error) {
	w.buf.Write(b)
	return w.ResponseWriter.Write(b)
}

func (w *bodyCapturingWriter) WriteString(s string) (int, error) {
	w.buf.WriteString(s)
	return w.ResponseWriter.WriteString(s)
}

// captureGinResponseBody returns the body bytes written to c during the current
// handler call, or nil if the context is nil or no body was captured.
func captureGinResponseBody(c *gin.Context) []byte {
	if c == nil {
		return nil
	}
	if cap, ok := c.Writer.(*bodyCapturingWriter); ok {
		b := cap.buf.Bytes()
		if len(b) == 0 {
			return nil
		}
		out := make([]byte, len(b))
		copy(out, b)
		return out
	}
	return nil
}

// InstallBodyCapture wraps c.Writer with a capturing writer so that
// captureGinResponseBody can read the body after the response is written.
// Call this before the handler writes any output; it is idempotent.
func InstallBodyCapture(c *gin.Context) {
	if c == nil {
		return
	}
	if _, ok := c.Writer.(*bodyCapturingWriter); ok {
		return // already installed
	}
	c.Writer = &bodyCapturingWriter{
		ResponseWriter: c.Writer,
		buf:            &bytes.Buffer{},
	}
}
