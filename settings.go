// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.
package fluxo

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

const settingsKey = "fluxo_settings"

// settings holds the App options that handlers need while serving a request.
type settings struct {
	errorHandler ErrorHandler
	maxBodyBytes int64
	strictJSON   bool
}

// defaultSettings applies to handlers served by a plain Gin engine.
var defaultSettings = &settings{}

func settingsOf(c *gin.Context) *settings {
	if v, ok := c.Get(settingsKey); ok {
		if s, ok := v.(*settings); ok {
			return s
		}
	}
	return defaultSettings
}

// prepare is the first middleware of every App: it makes the settings
// available to the handlers and limits the request body.
func (s *settings) prepare(c *gin.Context) {
	c.Set(settingsKey, s)
	if s.maxBodyBytes <= 0 || c.Request.Body == nil {
		return
	}
	// net/http closes the connection after an oversized body only when
	// MaxBytesReader gets its own ResponseWriter, not Gin's wrapper.
	var w http.ResponseWriter = c.Writer
	if u, ok := w.(interface{ Unwrap() http.ResponseWriter }); ok {
		w = u.Unwrap()
	}
	c.Request.Body = http.MaxBytesReader(w, c.Request.Body, s.maxBodyBytes)
}

// WithErrorHandler makes fn decide the status and the JSON body of every
// error answered by Handle, Serve, Middleware and HandleSSE. A nil fn restores
// DefaultErrorHandler. Like the other With methods, call it before serving.
func (a *App) WithErrorHandler(fn ErrorHandler) *App {
	a.settings.errorHandler = fn
	return a
}

// WithMaxBodyBytes limits request bodies to n bytes on every route, including
// plain Gin handlers and mounted ones. A typed handler answers a larger body
// with 413. There is no limit by default, or when n is not positive.
func (a *App) WithMaxBodyBytes(n int64) *App {
	a.settings.maxBodyBytes = n
	return a
}

// WithStrictJSON makes Handle, Serve and HandleSSE answer 400 to a JSON body
// with a key the request type has no field for, and to a missing body when the
// request type has fields only a JSON body or a form can fill. Middleware is
// not strict, since it may read only part of a body.
func (a *App) WithStrictJSON() *App {
	a.settings.strictJSON = true
	return a
}
