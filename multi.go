package espresso

import (
	"net/http"
	"reflect"
)

// multiHandler serves a handler with two or more extractors, for OpenAPIRouter,
// which has to read the handler's types and so cannot take the http.HandlerFunc
// that Lungo returns. ok is false for every other signature, which Handler
// judges. Router itself keeps to one extractor on the reflection path.
func multiHandler(fn any) (handler http.HandlerFunc, ok bool) {
	v := reflect.ValueOf(fn)
	if v.Kind() != reflect.Func {
		return nil, false
	}
	t := v.Type()
	if t.NumOut() != 2 || !t.Out(1).Implements(errorType) {
		return nil, false
	}

	extractors := 0
	for i := range t.NumIn() {
		arg := t.In(i)
		switch {
		case arg.Implements(contextType):
		// Extract has to fill what the handler receives, so a pointer.
		case arg.Kind() == reflect.Pointer && arg.Implements(fromRequestType):
			extractors++
		default:
			return nil, false
		}
	}
	if extractors < 2 {
		return nil, false
	}

	return func(w http.ResponseWriter, r *http.Request) {
		args := make([]reflect.Value, t.NumIn())
		for i := range t.NumIn() {
			arg := t.In(i)
			if arg.Implements(contextType) {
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
		if err, _ := results[1].Interface().(error); err != nil {
			writeHandlerError(w, r, err)
			return
		}
		writeAnyResponseOrError(w, r, results[0].Interface())
	}, true
}
