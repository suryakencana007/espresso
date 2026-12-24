package espresso

import (
	"context"
	"net/http"
)

type (
	strictJSONKey    struct{}
	extractErrorsKey struct{}
)

// StrictJSON is middleware that makes JSON[T] refuse a body with a field T does
// not have, so a misspelled field is an error instead of a value silently lost.
// Put it on every route with Use, or on some with With.
func StrictJSON() func(http.Handler) http.Handler { return withValue(strictJSONKey{}, true) }

// ExtractErrors is middleware that lets an application word the answer to a
// request an extractor refused. to gets the request and the extractor's error;
// the *Error it returns is written, and nil keeps the framework's own answer.
//
// The framework's answer carries the extractor's error text, which names Go
// types and parser positions, so an application with its own error language
// replaces it here:
//
//	router.Use(espresso.ExtractErrors(func(_ *http.Request, err error) *espresso.Error {
//	    return espresso.ErrBadRequest("Isi permintaan tidak bisa dibaca.").Wrap(err)
//	}))
func ExtractErrors(to func(*http.Request, error) *Error) func(http.Handler) http.Handler {
	return withValue(extractErrorsKey{}, to)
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

func mappedExtractError(r *http.Request, err error) *Error {
	if to, ok := r.Context().Value(extractErrorsKey{}).(func(*http.Request, error) *Error); ok && to != nil {
		return to(r, err)
	}
	return nil
}
