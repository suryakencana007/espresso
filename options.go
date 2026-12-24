package espresso

import (
	"context"
	"net/http"
)

type (
	strictJSONKey    struct{}
	extractErrorsKey struct{}
	handlerErrorsKey struct{}
)

// StrictJSON is middleware that makes JSON[T] refuse a body with a field T does
// not have, so a misspelled field is an error instead of a value silently lost.
// Put it on every route with Use, or on some with With.
func StrictJSON() func(http.Handler) http.Handler { return withValue(strictJSONKey{}, true) }

// ExtractErrors is middleware that lets an application word the answer to a
// request an extractor refused. to gets the request and the answer the
// framework would give, so that it can tell by its Status a body too large from
// one that could not be read. The *Error it returns is written instead; nil
// keeps the framework's.
//
// The framework's answer carries the extractor's error text, which names Go
// types and parser positions, so an application with its own error language
// replaces it here:
//
//	router.Use(espresso.ExtractErrors(func(_ *http.Request, e *espresso.Error) *espresso.Error {
//	    if e.StatusCode != http.StatusBadRequest {
//	        return nil
//	    }
//	    return espresso.ErrBadRequest("Isi permintaan tidak bisa dibaca.").Wrap(e)
//	}))
func ExtractErrors(to func(*http.Request, *Error) *Error) func(http.Handler) http.Handler {
	return withValue(extractErrorsKey{}, to)
}

// HandlerErrors is middleware that lets an application turn the errors its
// handlers return into responses, so that a handler returns its own error types
// instead of building an *Error. to gets the request and the error; the *Error it
// returns is written, and nil keeps the framework's own answer (500 for an error
// it does not know).
//
//	router.Use(espresso.HandlerErrors(func(_ *http.Request, err error) *espresso.Error {
//	    if errors.Is(err, store.ErrNotFound) {
//	        return espresso.ErrNotFound("Data tidak ditemukan.").Wrap(err)
//	    }
//	    return nil
//	}))
func HandlerErrors(to func(*http.Request, error) *Error) func(http.Handler) http.Handler {
	return withValue(handlerErrorsKey{}, to)
}

func withValue(key, value any) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), key, value)))
		})
	}
}

func strictJSON(ctx context.Context) bool {
	strict, _ := ctx.Value(strictJSONKey{}).(bool)
	return strict
}

func mappedExtractError(r *http.Request, err *Error) *Error {
	if to, ok := r.Context().Value(extractErrorsKey{}).(func(*http.Request, *Error) *Error); ok && to != nil {
		return to(r, err)
	}
	return nil
}
