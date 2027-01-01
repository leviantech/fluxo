// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.
package fluxo

import (
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
)

type App struct {
	router        *gin.Engine
	swagger       *SwaggerGenerator
	enableSwagger bool
	handlers      map[string]handlerInfo // Store handler type information
	settledRoutes map[string]bool        // routes the OpenAPI document does not take from the router
	settings      *settings
}

type handlerInfo struct {
	method      string
	path        string
	reqTypes    []reflect.Type // Support multiple request types (e.g., from middleware)
	resType     reflect.Type
	contentType string
}

func New() *App {
	gin.SetMode(gin.ReleaseMode)
	a := &App{
		router:        gin.New(),
		enableSwagger: false,
		handlers:      make(map[string]handlerInfo),
		settledRoutes: make(map[string]bool),
		settings:      &settings{},
	}
	a.router.Use(a.settings.prepare)
	return a
}

func (a *App) GET(path string, handlers ...gin.HandlerFunc) {
	// Check if this is a fluxo.Handle wrapper and extract type info if swagger is enabled
	if a.enableSwagger && len(handlers) > 0 {
		// We look at all handlers to find the one that was wrapped with fluxo.Handle
		for _, h := range handlers {
			a.captureHandlerInfo("GET", path, h)
		}
	}
	a.router.GET(path, handlers...)
}

// POST registers a POST handler
func (a *App) POST(path string, handlers ...gin.HandlerFunc) {
	// Check if this is a fluxo.Handle wrapper and extract type info if swagger is enabled
	if a.enableSwagger && len(handlers) > 0 {
		for _, h := range handlers {
			a.captureHandlerInfo("POST", path, h)
		}
	}
	a.router.POST(path, handlers...)
}

// PUT registers a PUT handler
func (a *App) PUT(path string, handlers ...gin.HandlerFunc) {
	// Check if this is a fluxo.Handle wrapper and extract type info if swagger is enabled
	if a.enableSwagger && len(handlers) > 0 {
		for _, h := range handlers {
			a.captureHandlerInfo("PUT", path, h)
		}
	}
	a.router.PUT(path, handlers...)
}

// DELETE registers a DELETE handler
func (a *App) DELETE(path string, handlers ...gin.HandlerFunc) {
	// Check if this is a fluxo.Handle wrapper and extract type info if swagger is enabled
	if a.enableSwagger && len(handlers) > 0 {
		for _, h := range handlers {
			a.captureHandlerInfo("DELETE", path, h)
		}
	}
	a.router.DELETE(path, handlers...)
}

// PATCH registers a PATCH handler
func (a *App) PATCH(path string, handlers ...gin.HandlerFunc) {
	// Check if this is a fluxo.Handle wrapper and extract type info if swagger is enabled
	if a.enableSwagger && len(handlers) > 0 {
		for _, h := range handlers {
			a.captureHandlerInfo("PATCH", path, h)
		}
	}
	a.router.PATCH(path, handlers...)
}

// Use adds middleware to the gin router
func (a *App) Use(middleware ...gin.HandlerFunc) {
	a.router.Use(middleware...)
}

// Group creates a route group with optional middleware. Typed handlers
// registered on it, or on a group nested in it, after WithSwagger are added to
// the OpenAPI document.
func (a *App) Group(path string, middleware ...gin.HandlerFunc) *gin.RouterGroup {
	return a.router.Group(path, middleware...)
}

// Mount serves h for every standard HTTP method (those of gin's Any) on path
// and on every path below it, after middleware. path must start with "/"; a
// trailing "/" is trimmed, so "/mcp" and "/mcp/" mount the same prefix.
// Mounting at the root ("/" or "") panics. A route already registered on path
// or below it, or registered there after Mount, conflicts with the mount, and
// Gin panics as it does for any conflicting route.
// The request reaches h unchanged: the prefix is not stripped from
// r.URL.Path (wrap h in http.StripPrefix for that). Mounted routes are not
// added to the OpenAPI document.
func (a *App) Mount(path string, h http.Handler, middleware ...gin.HandlerFunc) {
	if !strings.HasPrefix(path, "/") && path != "" {
		panic(fmt.Sprintf("fluxo: Mount path %q must start with \"/\"", path))
	}
	path = strings.TrimRight(path, "/")
	if path == "" {
		panic("fluxo: Mount cannot mount at the root path")
	}
	handlers := make([]gin.HandlerFunc, 0, len(middleware)+1)
	handlers = append(handlers, middleware...)
	handlers = append(handlers, gin.WrapH(h))
	a.router.Any(path, handlers...)
	a.router.Any(path+"/*mountpath", handlers...)
	for _, method := range documentedMethods {
		a.settledRoutes[method+":"+path] = true
		a.settledRoutes[method+":"+path+"/*mountpath"] = true
	}
}

func (a *App) Start(addr string) error {
	return a.router.Run(addr)
}

func (a *App) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.router.ServeHTTP(w, r)
}

// captureHandlerInfo attempts to extract type information from fluxo.Handle wrappers
func (a *App) captureHandlerInfo(method, path string, handler gin.HandlerFunc) {
	// BasePath spells the path as the router does, with a leading slash.
	a.settledRoutes[method+":"+a.router.Group(path).BasePath()] = true

	types := lookupHandlerTypes(handler)
	if types == nil {
		return
	}
	handlerKey := fmt.Sprintf("%s:%s", method, path)

	info := a.handlers[handlerKey]
	info.method = method
	info.path = path
	info.add(types)
	a.handlers[handlerKey] = info
}

// documentedMethods are the HTTP methods the OpenAPI document has room for.
var documentedMethods = []string{
	http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch,
}

// documentedHandlers returns the routes to document: those registered through
// the App, and the typed ones registered on a group, which is Gin's own type
// and tells only the router.
func (a *App) documentedHandlers() map[string]handlerInfo {
	handlers := maps.Clone(a.handlers)
	for _, route := range a.router.Routes() {
		key := route.Method + ":" + route.Path
		if a.settledRoutes[key] || !slices.Contains(documentedMethods, route.Method) {
			continue
		}
		types := lookupHandlerTypes(route.HandlerFunc)
		if types == nil {
			continue
		}
		info := handlerInfo{method: route.Method, path: route.Path}
		info.add(types)
		handlers[key] = info
	}
	return handlers
}

// add merges the types of one of the route's handlers into info.
func (info *handlerInfo) add(types *handlerTypes) {
	if !slices.Contains(info.reqTypes, types.req) {
		info.reqTypes = append(info.reqTypes, types.req)
	}
	if types.res != nil {
		info.resType = types.res
	}
	info.contentType = types.ct
}

// WithSwagger enables swagger documentation generation and serves it at /docs.
// Routes registered before it are not documented.
func (a *App) WithSwagger(title, version string, opts ...SwaggerOption) *App {
	for _, route := range a.router.Routes() {
		a.settledRoutes[route.Method+":"+route.Path] = true
	}
	a.enableSwagger = true
	a.swagger = NewSwaggerGenerator(title, version, opts...)
	a.EnableSwaggerUI("/docs")
	return a
}

// EnableSwaggerUI serves the Swagger UI at the specified path
func (a *App) EnableSwaggerUI(path string) {
	if !a.enableSwagger {
		panic("Swagger is not enabled. Call WithSwagger() first.")
	}

	// Serve the OpenAPI JSON spec (only if not already registered)
	if _, exists := a.handlers["GET:/openapi.json"]; !exists {
		a.GET("/openapi.json", func(c *gin.Context) {
			// Generate the OpenAPI spec dynamically when requested
			spec := a.swagger.Generate(a.documentedHandlers())
			c.JSON(http.StatusOK, spec)
		})
	}

	// Serve the Swagger UI
	if path != "/openapi.json" {
		a.GET(path, a.swagger.UIHandler())
	}
}
