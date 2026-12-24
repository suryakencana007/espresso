package espresso_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/suryakencana007/espresso/v2"
	"github.com/suryakencana007/espresso/v2/extractor"
	"github.com/suryakencana007/espresso/v2/openapi"
)

type byName struct {
	Name string `path:"name"`
}

var errGone = errors.New("gone")

func rename(_ context.Context, p *extractor.Path[byName], req *espresso.JSON[named]) (espresso.JSON[named], error) {
	if p.Data.Name == "gone" {
		return espresso.JSON[named]{}, errGone
	}
	return espresso.JSON[named]{Data: named{Name: p.Data.Name + ">" + req.Data.Name}}, nil
}

func TestOpenAPITakesTwoExtractors(t *testing.T) {
	gen := openapi.New("t", "1")
	r := espresso.OpenAPI(gen)
	r.With(mark("a"), espresso.StrictJSON()).Patch("/x/{name}", rename)

	op := gen.Spec().Paths["/x/{name}"].Patch
	if op == nil || op.RequestBody == nil || len(op.Parameters) != 1 {
		t.Fatalf("%+v", op)
	}
	w := send(r, http.MethodPatch, "/x/a", `{"name":"b"}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "a>b") || w.Header().Get("X-Passed") != "a" {
		t.Fatalf("%d %s %v", w.Code, w.Body, w.Header())
	}
	// Each extractor still refuses, and nothing of one request stays for the next.
	for body, want := range map[string]int{`{`: 400, `{"other":1}`: 400, `{}`: 200} {
		w := send(r, http.MethodPatch, "/x/c", body)
		if w.Code != want || strings.Contains(w.Body.String(), ">b") {
			t.Errorf("%q: %d %s", body, w.Code, w.Body)
		}
	}
	if w := send(r, http.MethodPatch, "/x/gone", `{}`); w.Code != http.StatusInternalServerError {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestHandlerErrorsMapsWhatAHandlerReturns(t *testing.T) {
	to := func(_ *http.Request, err error) *espresso.Error {
		if errors.Is(err, errGone) {
			return espresso.ErrNotFound("sudah tidak ada").Wrap(err)
		}
		return nil
	}
	gen := openapi.New("t", "1")
	r := espresso.OpenAPI(gen)
	r.With(espresso.HandlerErrors(to)).Patch("/x/{name}", rename)
	if w := send(r, http.MethodPatch, "/x/gone", `{}`); w.Code != http.StatusNotFound ||
		!strings.Contains(w.Body.String(), "sudah tidak ada") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}

	plain := espresso.Portafilter()
	plain.With(espresso.HandlerErrors(to)).Post("/y", espresso.Doppio(
		func(_ context.Context, req *espresso.JSON[named]) (espresso.JSON[named], error) {
			if req.Data.Name == "gone" {
				return espresso.JSON[named]{}, errGone
			}
			return espresso.JSON[named]{}, errors.New("unknown")
		}))
	for body, want := range map[string]int{`{"name":"gone"}`: 404, `{}`: 500} {
		if w := send(plain, http.MethodPost, "/y", body); w.Code != want {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
}

type appContext interface {
	context.Context
	User() string
}

func TestOpenAPITwoExtractorShapes(t *testing.T) {
	gen := openapi.New("t", "1")
	r := espresso.OpenAPI(gen)
	r.Patch("/x/{name}", func(_ context.Context, p *extractor.Path[byName], _ *espresso.JSON[named]) espresso.JSON[named] {
		return espresso.JSON[named]{Data: named{Name: p.Data.Name}, Header: http.Header{"ETag": {`"1"`}}}
	})
	w := send(r, http.MethodPatch, "/x/a", `{}`)
	if w.Code != http.StatusOK || w.Header().Get("ETag") != `"1"` || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("%d %v", w.Code, w.Header())
	}
	r.Post("/f/{name}", func(context.Context, *extractor.File, *extractor.Path[byName]) (espresso.JSON[named], error) {
		return espresso.JSON[named]{}, nil
	})
	if op := gen.Spec().Paths["/f/{name}"].Post; len(op.Parameters) != 1 {
		t.Fatalf("path parameter lost: %+v", op.Parameters)
	}
	for name, handler := range map[string]any{
		"an error alone": func(context.Context, *extractor.Path[byName], *espresso.JSON[named]) error {
			return nil
		},
		"a concrete error type": func(context.Context, *extractor.Path[byName], *espresso.JSON[named]) (espresso.JSON[named], *espresso.Error) {
			return espresso.JSON[named]{}, nil
		},
		"a narrower context": func(appContext, *extractor.Path[byName], *espresso.JSON[named]) (espresso.JSON[named], error) {
			return espresso.JSON[named]{}, nil
		},
		"three extractors": func(context.Context, *extractor.Path[byName], *extractor.Path[byName], *espresso.JSON[named]) (espresso.JSON[named], error) {
			return espresso.JSON[named]{}, nil
		},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: registered", name)
				}
			}()
			espresso.OpenAPI(openapi.New("t", "1")).Post("/y", handler)
		}()
	}
}

func TestHandlerErrorsSeesEveryErrorAndAsksOutwards(t *testing.T) {
	outer := func(_ *http.Request, err error) *espresso.Error {
		if errors.As(err, new(*espresso.Error)) {
			return nil
		}
		return espresso.ErrNotFound("outer")
	}
	inner := func(_ *http.Request, err error) *espresso.Error {
		if errors.Is(err, errGone) && !errors.As(err, new(*espresso.Error)) {
			return espresso.ErrNotFound("inner")
		}
		return nil
	}
	r := espresso.Portafilter()
	r.Use(espresso.HandlerErrors(outer))
	r.With(espresso.HandlerErrors(inner)).Post("/y", espresso.Doppio(
		func(_ context.Context, req *espresso.JSON[named]) (espresso.JSON[named], error) {
			switch req.Data.Name {
			case "gone":
				return espresso.JSON[named]{}, errGone
			case "taken":
				return espresso.JSON[named]{}, espresso.ErrConflict("taken").Wrap(errGone)
			}
			return espresso.JSON[named]{}, errors.New("unknown")
		}))
	for body, want := range map[string]string{`{"name":"gone"}`: "inner", `{"name":"taken"}`: "taken", `{}`: "outer"} {
		if w := send(r, http.MethodPost, "/y", body); !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
}
