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
