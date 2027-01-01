// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.
package fluxo

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"
)

type HTTPError struct {
	Status  int    `json:"status"`
	Message string `json:"message"`
}

func (e HTTPError) Error() string {
	return fmt.Sprintf("HTTP %d: %s", e.Status, e.Message)
}

func NewHTTPError(status int, message string) HTTPError {
	return HTTPError{
		Status:  status,
		Message: message,
	}
}

func BadRequest(message string) HTTPError {
	return NewHTTPError(400, message)
}

func Unauthorized(message string) HTTPError {
	return NewHTTPError(401, message)
}

func Forbidden(message string) HTTPError {
	return NewHTTPError(403, message)
}

func NotFound(message string) HTTPError {
	return NewHTTPError(404, message)
}

func InternalServerError(message string) HTTPError {
	return NewHTTPError(500, message)
}

// BindSource tells which part of reading a request failed.
type BindSource string

// The Bind constants are the values of BindError.Source. BindContentType is a
// body in a format the request type has no fields for; BindValidation is a
// request that was read but broke a validate rule.
const (
	BindJSON        BindSource = "JSON"
	BindForm        BindSource = "Form"
	BindMultipart   BindSource = "Multipart"
	BindQuery       BindSource = "Query"
	BindPath        BindSource = "Path"
	BindHeader      BindSource = "Header"
	BindContentType BindSource = "Content-Type"
	BindValidation  BindSource = "Validation"
)

// BindError reports a request that could not be read into the handler's
// request type or did not pass its validation; the handler has not run.
type BindError struct {
	// Status is 413 for a body over the size limit, 415 for a form body the
	// request type has no form fields for, and 400 otherwise.
	Status int
	Source BindSource
	Err    error
}

func (e *BindError) Error() string {
	switch e.Source {
	case BindValidation:
		return fmt.Sprintf("Validation failed: %v", e.Err)
	case BindContentType:
		return e.Err.Error()
	}
	return fmt.Sprintf("%s binding failed: %v", e.Source, e.Err)
}

func (e *BindError) Unwrap() error { return e.Err }

func newBindError(source BindSource, err error) *BindError {
	status := http.StatusBadRequest
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		status = http.StatusRequestEntityTooLarge
	}
	return &BindError{Status: status, Source: source, Err: err}
}

// ErrorHandler turns an error into the status and the JSON body of the
// response; a nil body sends the status alone. The error is a *BindError when
// the request could not be read, and otherwise what the handler returned or
// why its result could not be encoded as JSON; use errors.As, since it may be
// wrapped. After an event stream has started the status is ignored and the
// body is the data of an "error" event, null when the body is nil. A body that
// cannot be encoded is logged and replaced by that of an unknown error.
//
// The handler replaces DefaultErrorHandler entirely, including its logging.
type ErrorHandler func(ctx *Context, err error) (status int, body any)

// DefaultErrorHandler answers a *BindError with {"error": "<message>"} and an
// HTTPError, wrapped or not, with itself. The text of any other error may hold
// internal details, so it is only logged with slog and the client gets 500
// {"error": "Internal server error"}.
func DefaultErrorHandler(ctx *Context, err error) (int, any) {
	var bindErr *BindError
	if errors.As(err, &bindErr) {
		return bindErr.Status, gin.H{"error": bindErr.Error()}
	}
	if httpErr, ok := asHTTPError(err); ok {
		return httpErr.Status, httpErr
	}
	logError(ctx.Context, "fluxo: request failed", err)
	return http.StatusInternalServerError, internalErrorBody()
}

// asHTTPError finds an HTTPError, by value or by pointer, in err's chain.
func asHTTPError(err error) (HTTPError, bool) {
	var httpErr HTTPError
	if errors.As(err, &httpErr) {
		return httpErr, true
	}
	var p *HTTPError
	if errors.As(err, &p) && p != nil {
		return *p, true
	}
	return HTTPError{}, false
}

func logError(c *gin.Context, msg string, err error) {
	slog.ErrorContext(c.Request.Context(), msg,
		"method", c.Request.Method, "route", c.FullPath(), "error", err)
}

// respondError answers err as the App's error handler decides, unless a
// response has already been written; err is then only logged.
func respondError(c *gin.Context, err error) {
	if c.Writer.Written() {
		logError(c, "fluxo: request failed after the response was written", err)
		return
	}
	handle := settingsOf(c).errorHandler
	if handle == nil {
		handle = DefaultErrorHandler
	}
	status, body := handle(&Context{Context: c}, err)
	if c.Writer.Written() {
		return
	}
	if status < 100 || status > 999 { // net/http panics on these
		status = http.StatusInternalServerError
	}
	if body == nil {
		c.Status(status)
		c.Writer.WriteHeaderNow()
		return
	}
	if err := writeJSON(c, status, body); err != nil {
		logError(c, "fluxo: error response could not be encoded", err)
		c.JSON(http.StatusInternalServerError, internalErrorBody())
	}
}

func internalErrorBody() gin.H { return gin.H{"error": "Internal server error"} }

// writeJSON sends body. An error means that it cannot be encoded and that
// nothing has been sent.
func writeJSON(c *gin.Context, status int, body any) error {
	_, typed := c.Writer.Header()["Content-Type"]
	failures := len(c.Errors)
	c.JSON(status, body)
	if len(c.Errors) == failures || c.Writer.Written() {
		return nil
	}
	// Undo what Gin left behind: the caller answers this error.
	err := c.Errors[failures].Err
	c.Errors = c.Errors[:failures]
	if !typed {
		c.Writer.Header().Del("Content-Type")
	}
	return err
}

// respond sends res with the status set by the handler, 200 by default. A
// handler that has written its own response is left alone, and a redirect,
// which Gin only writes a body for on GET, is sent without res. A res that
// cannot be encoded is an error like one the handler returned.
func respond(c *gin.Context, res any) {
	if c.Writer.Written() {
		return
	}
	status := c.Writer.Status()
	if status >= 300 && status < 400 && c.Writer.Header().Get("Location") != "" {
		c.Writer.WriteHeaderNow()
		return
	}
	if err := writeJSON(c, status, res); err != nil {
		respondError(c, fmt.Errorf("encoding the response: %w", err))
	}
}
