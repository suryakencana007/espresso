package espresso

import (
	"net/http"
	"reflect"

	"github.com/rs/zerolog/log"

	"github.com/suryakencana007/espresso/v2/openapi"
)

// OpenAPIOptions configures OpenAPI generation for a route.
type OpenAPIOptions struct {
	Summary     string
	Description string
	Tags        []string
	Deprecated  bool
}

// OpenAPIRouter wraps Router with OpenAPI generation support.
// Allows automatic OpenAPI spec generation from route handlers.
//
// Example:
//
//	gen := openapi.New("My API", "1.0.0").
//	    Description("REST API").
//	    Server("http://localhost:8080", "Development")
//
//	router := OpenAPIRouter(gen)
//	router.Get("/users", getUsers, openapi.Tags("users"))
//	router.Post("/users", createUser, openapi.Summary("Create user"))
//
//	http.Handle("/openapi.json", gen.Handler())
//	http.Handle("/docs", openapi.ScalarUI(gen.Handler()))
type OpenAPIRouter struct {
	router *Router
	gen    *openapi.Generator

	// errs records introspection failures from the fluent Get/Post/… chain.
	// Those methods cannot return an error through the chain, so a failure is
	// logged and recorded here rather than silently dropping the route. Inspect
	// via Errors().
	errs []error
	// root is the router With was called on; nil for that router itself.
	root *OpenAPIRouter
}

// OpenAPI creates an OpenAPI-enabled router.
func OpenAPI(gen *openapi.Generator) *OpenAPIRouter {
	return &OpenAPIRouter{
		router: Portafilter(),
		gen:    gen,
	}
}

// Use adds HTTP-level middleware.
func (r *OpenAPIRouter) Use(mw ...func(http.Handler) http.Handler) *OpenAPIRouter {
	r.router.Use(mw...)
	return r
}

// WithState adds application state.
func (r *OpenAPIRouter) WithState(state any) *OpenAPIRouter {
	r.router.WithState(state)
	return r
}

// With returns a view of r whose routes also pass through mw. They are
// documented in the same specification and served by r, and the handler is
// still read for its types, which wrapping it in middleware by hand would hide.
// Say what the middleware asks of a caller with openapi.Security.
//
//	router.With(requireAdmin).Delete("/users/{id}", deleteUser,
//	    openapi.Security("bearer"))
func (r *OpenAPIRouter) With(mw ...func(http.Handler) http.Handler) *OpenAPIRouter {
	root := r
	if r.root != nil {
		root = r.root
	}
	return &OpenAPIRouter{router: r.router.With(mw...), gen: r.gen, root: root}
}

// Get registers a GET handler with OpenAPI documentation.
func (r *OpenAPIRouter) Get(path string, handler any, opts ...openapi.OperationOption) *OpenAPIRouter {
	r.registerPath(http.MethodGet, path, handler, opts...)
	r.router.Get(path, served(handler))
	return r
}

// Post registers a POST handler with OpenAPI documentation.
func (r *OpenAPIRouter) Post(path string, handler any, opts ...openapi.OperationOption) *OpenAPIRouter {
	r.registerPath(http.MethodPost, path, handler, opts...)
	r.router.Post(path, served(handler))
	return r
}

// Put registers a PUT handler with OpenAPI documentation.
func (r *OpenAPIRouter) Put(path string, handler any, opts ...openapi.OperationOption) *OpenAPIRouter {
	r.registerPath(http.MethodPut, path, handler, opts...)
	r.router.Put(path, served(handler))
	return r
}

// Delete registers a DELETE handler with OpenAPI documentation.
func (r *OpenAPIRouter) Delete(path string, handler any, opts ...openapi.OperationOption) *OpenAPIRouter {
	r.registerPath(http.MethodDelete, path, handler, opts...)
	r.router.Delete(path, served(handler))
	return r
}

// Patch registers a PATCH handler with OpenAPI documentation.
func (r *OpenAPIRouter) Patch(path string, handler any, opts ...openapi.OperationOption) *OpenAPIRouter {
	r.registerPath(http.MethodPatch, path, handler, opts...)
	r.router.Patch(path, served(handler))
	return r
}

// Options registers an OPTIONS handler with OpenAPI documentation.
func (r *OpenAPIRouter) Options(path string, handler any, opts ...openapi.OperationOption) *OpenAPIRouter {
	r.registerPath(http.MethodOptions, path, handler, opts...)
	r.router.Options(path, served(handler))
	return r
}

// Head registers a HEAD handler with OpenAPI documentation.
func (r *OpenAPIRouter) Head(path string, handler any, opts ...openapi.OperationOption) *OpenAPIRouter {
	r.registerPath(http.MethodHead, path, handler, opts...)
	r.router.Head(path, served(handler))
	return r
}

// served is what the router is given for handler: itself, unless it has more
// extractors than the router's reflection path takes.
func served(handler any) any {
	if h, ok := multiHandler(handler); ok {
		return h
	}
	return handler
}

// registerPath introspects the handler and generates OpenAPI documentation.
// Because it is called from the fluent Get/Post/… chain (which returns
// *OpenAPIRouter, not error), an introspection failure cannot be returned. It is
// logged and recorded on the router (see Errors) instead of being silently
// dropped, so a route never vanishes from the spec without a trace.
func (r *OpenAPIRouter) registerPath(method, path string, handler any, opts ...openapi.OperationOption) {
	info, err := openapi.Introspect(handler)
	if err != nil {
		log.Error().Err(err).Str("method", method).Str("path", path).
			Msg("openapi: handler introspection failed; route omitted from spec")
		root := r
		if r.root != nil {
			root = r.root
		}
		root.errs = append(root.errs, err)
		return
	}

	op := openapi.BuildPathOperation(r.gen, info, opts...)
	r.gen.AddPath(method, path, *op)
}

// Errors returns introspection failures accumulated by the fluent registration
// chain (Get/Post/…). It is empty when every handler was introspected
// successfully. RegisterHandler returns its error directly and does not record
// it here.
func (r *OpenAPIRouter) Errors() []error {
	if r.root != nil {
		return r.root.errs
	}
	return r.errs
}

// Brew starts the server.
func (r *OpenAPIRouter) Brew(opts ...ServerOption) {
	r.router.Brew(opts...)
}

// Router returns the underlying Router.
func (r *OpenAPIRouter) Router() *Router {
	return r.router
}

// Generator returns the OpenAPI generator.
func (r *OpenAPIRouter) Generator() *openapi.Generator {
	return r.gen
}

// ServeOpenAPI registers a route to serve the OpenAPI specification as JSON.
// This is a convenience method to add the spec endpoint to the router.
//
// Example:
//
//	router := espresso.OpenAPI(gen).
//		Get("/api/users", getUsers).
//		ServeOpenAPI("/openapi.json").
//		Brew(espresso.WithAddr(":8080"))
func (r *OpenAPIRouter) ServeOpenAPI(path string) *OpenAPIRouter {
	r.router.Get(path, r.gen.Handler())
	return r
}

// ServeDocs registers a route to serve the Scalar UI documentation interface.
// specPath should be the path where the OpenAPI spec is served (e.g., "/openapi.json").
//
// Example:
//
//	router := espresso.OpenAPI(gen).
//		Get("/api/users", getUsers).
//		ServeOpenAPI("/openapi.json").
//		ServeDocs("/docs", "/openapi.json").
//		Brew(espresso.WithAddr(":8080"))
func (r *OpenAPIRouter) ServeDocs(docsPath, specPath string) *OpenAPIRouter {
	r.router.Get(docsPath, openapi.ScalarUIHandler(specPath))
	return r
}

// ServeOpenAPIWithDocs is a convenience method that serves both the OpenAPI spec
// and documentation UI in one call.
//
// Example:
//
//	router := espresso.OpenAPI(gen).
//		Get("/api/users", getUsers).
//		ServeOpenAPIWithDocs("/openapi.json", "/docs").
//		Brew(espresso.WithAddr(":8080"))
func (r *OpenAPIRouter) ServeOpenAPIWithDocs(specPath, docsPath string) *OpenAPIRouter {
	r.ServeOpenAPI(specPath)
	r.ServeDocs(docsPath, specPath)
	return r
}

// ServeHTTP implements http.Handler.
func (r *OpenAPIRouter) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.router.ServeHTTP(w, req)
}

// Genuine route auto-registration — walking a live *Router and registering each
// of its routes into an OpenAPI spec — is possible future work. The previous
// AutoRegister symbol was a no-op stub whose godoc promised this behavior but did
// nothing, so it was removed in v2.3 (task-03) rather than left to mislead
// callers. Use RegisterHandler (below) or the OpenAPIRouter fluent API for now.

// RegisterHandler registers a single handler to OpenAPI with explicit options.
// Use this when automatic introspection is not enough.
//
// Example:
//
//	gen := openapi.New("My API", "1.0.0")
//	err := espresso.RegisterHandler(gen, "GET", "/users/{id}", getUserHandler,
//	    openapi.Tags("users"),
//	    openapi.Summary("Get user by ID"),
//	    openapi.Status("200", openapi.Response{
//	        Description: "User found",
//	    }),
//	)
func RegisterHandler(gen *openapi.Generator, method, path string, handler any, opts ...openapi.OperationOption) error {
	info, err := openapi.Introspect(handler)
	if err != nil {
		return err
	}

	op := openapi.BuildPathOperation(gen, info, opts...)
	gen.AddPath(method, path, *op)
	return nil
}

// InferTypeFromStruct generates an OpenAPI schema from a struct type.
// Useful for manually documenting request/response types.
//
// Example:
//
//	type User struct {
//	    ID    int    `json:"id" doc:"User ID"`
//	    Name  string `json:"name" doc:"User name"`
//	    Email string `json:"email,omitempty" doc:"User email"`
//	}
//
//	gen := openapi.New("My API", "1.0.0")
//	espresso.InferTypeFromStruct(gen, "User", User{})
func InferTypeFromStruct(gen *openapi.Generator, name string, v any) {
	t := reflect.TypeOf(v)
	if t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	gen.Schema(name, t)
}
