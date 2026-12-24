package espresso

import (
	"context"
	"net/http"
	"slices"

	"github.com/suryakencana007/espresso/v2/internal/bodylimit"
)

// ShutdownHook is a function invoked during graceful shutdown.
// The context respects the configured shutdown timeout.
// Hooks should return promptly; exceeding the context deadline will cause
// the shutdown process to proceed to the next hook.
type ShutdownHook func(ctx context.Context) error

// Router wraps http.ServeMux with fluent API for route registration.
// Implements http.Handler for use with http.ListenAndServe or Brew.
//
// Middleware is applied in two levels:
//   - HTTP Middleware (Use): Runs before extraction, operates on raw HTTP
//   - Service Layers (PostWith, GetWith, etc.): Runs after extraction, operates on typed Req/Res
//
// Example (traditional style):
//
//	router := Portafilter()
//	router.Use(httpmiddleware.RequestIDMiddleware(), httpmiddleware.RecoverMiddleware())
//	router.Get("/health", func() string { return "ok" })
//	router.Post("/users", UserService{})
//	router.Brew()
//
// Example (chain pattern):
//
//	Portafilter().
//		Use(httpmiddleware.RequestIDMiddleware(), httpmiddleware.RecoverMiddleware()).
//		Get("/health", func() string { return "ok" }).
//		Post("/users", CreateUser).
//		Put("/users/{id}", UpdateUser).
//		Delete("/users/{id}", DeleteUser).
//		Brew(espresso.WithAddr(":3000"))
type Router struct {
	mux           *http.ServeMux
	middleware    []func(http.Handler) http.Handler
	state         any
	shutdownHooks []ShutdownHook
	wsReg         *wsRegistry
	sseReg        *sseStreamRegistry
	// root is the router With was called on; nil for that router itself.
	root *Router
}

// Portafilter creates a new Router with an initialized ServeMux.
// Named after the portafilter in espresso machines - the component that holds
// the filter basket and directs the brewing process.
//
// Example:
//
//	router := espresso.Portafilter()
//	router.Get("/health", Ristretto(healthCheck))
//	router.Brew()
func Portafilter() *Router {
	return &Router{
		mux:    http.NewServeMux(),
		wsReg:  newWSRegistry(),
		sseReg: newSSERegistry(),
	}
}

// routerRegistries carries a Router's stream registries through the request
// context so handler wrappers (WebSocketSimple, StreamSimple, etc.) can
// register the connections they create against the owning Router. This
// replaces the v1.x package-global registries (defaultRegistry,
// defaultSSERegistry), which leaked between sibling Routers in the same
// process.
type routerRegistries struct {
	ws  *wsRegistry
	sse *sseStreamRegistry
}

type registryCtxKey struct{}

// withRouterRegistries returns a context carrying the given registries so
// handler wrappers can look them up via routerRegistriesFrom.
func withRouterRegistries(ctx context.Context, r *Router) context.Context {
	return context.WithValue(ctx, registryCtxKey{}, routerRegistries{ws: r.wsReg, sse: r.sseReg})
}

// routerRegistriesFrom retrieves the per-Router registries from the request
// context. If the handler is invoked outside a Router (e.g., wired into a
// non-Espresso mux), the second return is false; callers should treat
// add/remove as no-ops in that case rather than panic — the connection
// still works, the user just opts out of graceful-shutdown integration.
func routerRegistriesFrom(ctx context.Context) (routerRegistries, bool) {
	regs, ok := ctx.Value(registryCtxKey{}).(routerRegistries)
	return regs, ok
}

// Use adds HTTP-level middleware that runs before request extraction.
// Middleware is applied to all routes registered after Use() is called.
// Middleware is applied in the order it's added (first = outermost).
//
// Example:
//
//	router.Use(httpmiddleware.RequestIDMiddleware())
//	router.Use(httpmiddleware.RecoverMiddleware())
//	router.Use(httpmiddleware.CORSMiddleware(httpmiddleware.DefaultCORSConfig))
func (r *Router) Use(mw ...func(http.Handler) http.Handler) *Router {
	r.middleware = append(r.middleware, mw...)
	return r
}

// With returns a view of r whose routes also pass through mw, inside the
// middleware r has at this moment. It registers on the same mux, so the routes
// are served by r; middleware added to r afterwards does not apply to the view.
// The first of mw is the outermost.
//
//	router.Use(logging)
//	router.Get("/health", health)
//	router.With(requireAdmin).Delete("/users/{id}", deleteUser)
func (r *Router) With(mw ...func(http.Handler) http.Handler) *Router {
	view := *r
	view.middleware = append(slices.Clip(r.middleware), mw...)
	view.root = r.base()
	return &view
}

// base is the router that serves: r, or the one it is a view of.
func (r *Router) base() *Router {
	if r.root != nil {
		return r.root
	}
	return r
}

// OnShutdown registers a hook to run during graceful shutdown.
// Hooks run in the order they were registered, before the HTTP server
// stops accepting new connections. Each hook receives a context with
// the configured shutdown timeout.
//
// Multiple OnShutdown calls accumulate hooks. This method returns the
// router for chaining.
//
// Example:
//
//	router.
//	    OnShutdown(func(ctx context.Context) error {
//	        return db.Close()
//	    }).
//	    OnShutdown(func(ctx context.Context) error {
//	        return cache.Flush(ctx)
//	    })
func (r *Router) OnShutdown(hook ShutdownHook) *Router {
	root := r.base()
	root.shutdownHooks = append(root.shutdownHooks, hook)
	return r
}

// WithState adds application state to the router context.
// State is immutable and available to all handlers via GetState[T] or State[T] extractor.
// This is the recommended way to provide application-wide dependencies (DB, config, etc.).
//
// Example:
//
//	appState := AppState{DB: db, Config: config}
//	router := espresso.Portafilter().
//	    WithState(appState).
//	    Get("/users", espresso.Doppio(getUsers))
//
//	// In handler:
//	func getUsers(ctx context.Context, req *espresso.JSON[Req]) (Res, error) {
//	    state := espresso.MustGetState[AppState](ctx)
//	    users := state.DB.FindAllUsers()
//	    return Res{Data: users}, nil
//	}
func (r *Router) WithState(state any) *Router {
	r.state = state
	r.middleware = append([]func(http.Handler) http.Handler{WithStateMiddleware(state)}, r.middleware...)
	return r
}

// WithJSONBodyLimit sets the maximum request body size (in bytes) that
// the framework's body-reading extractors will accept. Applies to
// JSON[T], extractor.RawBody, extractor.RawBodyWithHeaders, and
// extractor.XML[T]. Bodies larger than the cap are rejected with a 413
// Payload Too Large canonical envelope; the underlying handler is not
// called. The default (when this option is not set) is MaxPayloadSize
// (1 MB, defined in http.go).
//
// Non-positive limits are silently coerced to the default so a
// misconfiguration cannot uncap the framework. Register before routes so
// the injecting middleware is bound at Get/Post registration time.
//
// Example:
//
//	router := espresso.Portafilter().
//	    WithJSONBodyLimit(5 * 1024 * 1024). // allow 5 MB uploads
//	    Post("/api/documents", handleUpload)
func (r *Router) WithJSONBodyLimit(limit int64) *Router {
	if limit <= 0 {
		limit = MaxPayloadSize
	}
	r.middleware = append([]func(http.Handler) http.Handler{bodylimit.Middleware(limit)}, r.middleware...)
	return r
}

// Get registers a handler for GET requests.
// Returns *Router for method chaining.
func (r *Router) Get(path string, f any) *Router {
	handler := r.applyMiddleware(r.Handle(f))
	r.mux.HandleFunc("GET "+path, handler)
	return r
}

// Post registers a handler for POST requests.
// Returns *Router for method chaining.
func (r *Router) Post(path string, f any) *Router {
	handler := r.applyMiddleware(r.Handle(f))
	r.mux.HandleFunc("POST "+path, handler)
	return r
}

// Put registers a handler for PUT requests.
// Returns *Router for method chaining.
func (r *Router) Put(path string, f any) *Router {
	handler := r.applyMiddleware(r.Handle(f))
	r.mux.HandleFunc("PUT "+path, handler)
	return r
}

// Delete registers a handler for DELETE requests.
// Returns *Router for method chaining.
func (r *Router) Delete(path string, f any) *Router {
	handler := r.applyMiddleware(r.Handle(f))
	r.mux.HandleFunc("DELETE "+path, handler)
	return r
}

// Patch registers a handler for PATCH requests.
// Returns *Router for method chaining.
func (r *Router) Patch(path string, f any) *Router {
	handler := r.applyMiddleware(r.Handle(f))
	r.mux.HandleFunc("PATCH "+path, handler)
	return r
}

// Options registers a handler for OPTIONS requests.
// Returns *Router for method chaining.
func (r *Router) Options(path string, f any) *Router {
	handler := r.applyMiddleware(r.Handle(f))
	r.mux.HandleFunc("OPTIONS "+path, handler)
	return r
}

// Head registers a handler for HEAD requests.
// Returns *Router for method chaining.
func (r *Router) Head(path string, f any) *Router {
	handler := r.applyMiddleware(r.Handle(f))
	r.mux.HandleFunc("HEAD "+path, handler)
	return r
}

// applyMiddleware wraps the handler with all registered middleware.
func (r *Router) applyMiddleware(handler http.HandlerFunc) http.HandlerFunc {
	result := http.Handler(handler)
	for i := len(r.middleware) - 1; i >= 0; i-- {
		result = r.middleware[i](result)
	}
	return result.ServeHTTP
}

func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	ctx := withRouterRegistries(req.Context(), r)
	r.mux.ServeHTTP(w, req.WithContext(ctx))
}

// Handle converts handler types to http.HandlerFunc.
// Supported types:
//   - func() T - returns T (auto-wrapped as Text or JSON)
//   - func(*Req) T - extracts Req via FromRequest interface
//   - func(context.Context, *Req) (T, error) - full control
//   - Service[T, R] interface - calls Service.Call method
//
// Path patterns support Go 1.22+ ServeMux syntax (static, wildcards).
// Handler analysis occurs at registration time for performance.
func (r *Router) Handle(f any) http.HandlerFunc {
	return Handler(f)
}
