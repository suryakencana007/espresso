package espresso

import (
	"net/http"
	"reflect"
)

// multiHandler serves a handler with two extractors, for OpenAPIRouter, which
// has to read the handler's types and so cannot take the http.HandlerFunc that
// Lungo returns. It takes what Lungo takes, with or without the error. ok is
// false for every other signature, which Handler judges. Router itself keeps to
// one extractor on the reflection path.
func multiHandler(fn any) (handler http.HandlerFunc, ok bool) {
	v := reflect.ValueOf(fn)
	if v.Kind() != reflect.Func || !isTwoExtractorShape(v.Type()) {
		return nil, false
	}
	t := v.Type()

	return func(w http.ResponseWriter, r *http.Request) {
		args := make([]reflect.Value, t.NumIn())
		for i := range t.NumIn() {
			arg := t.In(i)
			if arg == contextType {
				args[i] = reflect.ValueOf(r.Context())
				continue
			}
			req := reflect.New(arg.Elem())
			extractor, _ := req.Interface().(FromRequest) // checked above
			if err := extractor.Extract(r); err != nil {
				writeExtractError(w, r, err)
				return
			}
			args[i] = req
		}

		results := v.Call(args)
		if len(results) == 2 {
			if err, _ := results[1].Interface().(error); err != nil {
				writeHandlerError(w, r, err)
				return
			}
		}
		writeAnyResponseOrError(w, r, results[0].Interface())
	}, true
}

// isTwoExtractorShape reports whether multiHandler can serve a function of type t.
func isTwoExtractorShape(t reflect.Type) bool {
	// error itself: a concrete type's nil pointer would read as an error.
	if t.NumOut() == 0 || t.NumOut() > 2 || t.NumOut() == 2 && t.Out(1) != errorType {
		return false
	}
	// As with Lungo: else a lone error would be written as a 200 body.
	if !t.Out(0).Implements(intoResponseType) {
		return false
	}
	extractors := 0
	for i := range t.NumIn() {
		arg := t.In(i)
		switch {
		// The request's context is what it gets, so no narrower interface.
		case arg == contextType:
		// Extract has to fill what the handler receives, so a pointer.
		case arg.Kind() == reflect.Pointer && arg.Implements(fromRequestType):
			extractors++
		default:
			return false
		}
	}
	return extractors == 2
}

var intoResponseType = reflect.TypeFor[IntoResponse]()
