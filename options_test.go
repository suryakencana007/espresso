package espresso_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/suryakencana007/espresso/v2"
	"github.com/suryakencana007/espresso/v2/extractor"
	"github.com/suryakencana007/espresso/v2/openapi"
)

type uid [16]byte

func (u *uid) UnmarshalText(b []byte) error {
	if len(b) != 2 {
		return http.ErrNotSupported
	}
	copy(u[:], b)
	return nil
}

type named struct {
	Name string `json:"name"`
}

func echo(_ context.Context, req *espresso.JSON[named]) (espresso.JSON[named], error) {
	return espresso.JSON[named]{Data: req.Data}, nil
}

func deny(http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) })
}

func mark(name string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Add("X-Passed", name)
			next.ServeHTTP(w, r)
		})
	}
}

func send(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w
}

func TestWithGuardsOnlyItsRoutes(t *testing.T) {
	r := espresso.Portafilter()
	r.Use(mark("all"))
	view := r.With(mark("a"))
	view.With(mark("b")).Post("/both", espresso.Doppio(echo))
	view.With(deny).Post("/closed", espresso.Doppio(echo))
	// Siblings do not share one another's middleware.
	view.With(mark("c")).Post("/other", espresso.Doppio(echo))
	r.Post("/open", espresso.Doppio(echo))

	for path, want := range map[string]string{"/both": "all,a,b", "/other": "all,a,c", "/open": "all"} {
		w := send(r, http.MethodPost, path, `{}`)
		if got := strings.Join(w.Header().Values("X-Passed"), ","); w.Code != http.StatusOK || got != want {
			t.Errorf("%s: %d passed %q, want %q", path, w.Code, got, want)
		}
	}
	if w := send(r, http.MethodPost, "/closed", `{}`); w.Code != http.StatusForbidden {
		t.Errorf("closed: %d", w.Code)
	}
}

func TestAShutdownHookRunsWhicheverIsServed(t *testing.T) {
	r := espresso.Portafilter()
	view := r.With(mark("a"))
	ran := make(chan struct{}, 2)
	hook := func(context.Context) error { ran <- struct{}{}; return nil }
	view.OnShutdown(hook)
	r.OnShutdown(hook)
	for name, served := range map[string]*espresso.Router{"router": r, "view": view} {
		brew(t, served)
		if len(ran) != 2 {
			t.Fatalf("%s: %d hooks ran", name, len(ran))
		}
		<-ran
		<-ran
	}
}

func brew(t *testing.T, r *espresso.Router) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- r.BrewContext(ctx, espresso.WithAddr("127.0.0.1:0")) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done
}

func TestOpenAPIKeepsAGuardedRoute(t *testing.T) {
	gen := openapi.New("t", "1")
	r := espresso.OpenAPI(gen)
	r.With(deny).Post("/closed", espresso.Doppio(echo))
	r.With(deny).Post("/typed", echo, openapi.Security("bearer"))
	spec := gen.Spec()
	if spec.Paths["/typed"].Post == nil || spec.Paths["/typed"].Post.RequestBody == nil {
		t.Fatalf("the typed handler is not documented: %+v", spec.Paths)
	}
	if w := send(r, http.MethodPost, "/typed", `{}`); w.Code != http.StatusForbidden {
		t.Fatalf("%d", w.Code)
	}
	// A wrapped handler cannot be read: that is told at the router, not the view.
	if len(r.Errors()) != 1 {
		t.Fatalf("errors: %v", r.Errors())
	}
}

func TestStrictJSON(t *testing.T) {
	r := espresso.Portafilter()
	r.Post("/loose", espresso.Doppio(echo))
	r.With(espresso.StrictJSON()).Post("/strict", espresso.Doppio(echo))
	if w := send(r, http.MethodPost, "/loose", `{"name":"a","unknown":"b"}`); w.Code != http.StatusOK {
		t.Fatalf("loose: %d %s", w.Code, w.Body)
	}
	if w := send(r, http.MethodPost, "/strict", `{"name":"a"}`); w.Code != http.StatusOK {
		t.Fatalf("strict: %d %s", w.Code, w.Body)
	}
	for _, body := range []string{`{"unknown":"b"}`, `{"name":"a"} {}`, `{"name":"a"}x`, ``} {
		if w := send(r, http.MethodPost, "/strict", body); w.Code != http.StatusBadRequest {
			t.Errorf("%q: %d %s", body, w.Code, w.Body)
		}
	}
}

func TestExtractErrorsWordsTheAnswer(t *testing.T) {
	r := espresso.Portafilter()
	to := func(_ *http.Request, err *espresso.Error) *espresso.Error {
		if err.StatusCode != http.StatusBadRequest {
			return nil
		}
		return espresso.ErrBadRequest("tidak terbaca").Wrap(err)
	}
	r.With(espresso.ExtractErrors(to)).Post("/x", espresso.Doppio(echo))
	if w := send(r, http.MethodPost, "/x", `{`); w.Code != http.StatusBadRequest ||
		!strings.Contains(w.Body.String(), "tidak terbaca") || strings.Contains(w.Body.String(), "invalid JSON") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	// A body too large stays that, unless the application says otherwise.
	small := espresso.Portafilter().WithJSONBodyLimit(4)
	small.With(espresso.ExtractErrors(to)).Post("/x", espresso.Doppio(echo))
	if w := send(small, http.MethodPost, "/x", `{"name":"abc"}`); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

type level int

func (l *level) UnmarshalText([]byte) error { return http.ErrNotSupported }

type optional struct {
	ID    *uid       `query:"id"`
	When  *time.Time `query:"when"`
	Level level      `query:"level"`
}

// A pointer is filled when given, and a basic kind is parsed as before.
func TestOptionalTextFieldsAndBasicKinds(t *testing.T) {
	var got optional
	r := espresso.Portafilter()
	r.Get("/x", espresso.Doppio(func(_ context.Context, q *extractor.Query[optional]) (espresso.Text, error) {
		got = q.Data
		return espresso.Text{Body: "ok"}, nil
	}))
	if w := send(r, http.MethodGet, "/x?level=4", ""); w.Code != http.StatusOK || got.ID != nil || got.When != nil || got.Level != 4 {
		t.Fatalf("%d %s %+v", w.Code, w.Body, got)
	}
	w := send(r, http.MethodGet, "/x?id=ab&when=2020-01-02T00:00:00Z", "")
	if w.Code != http.StatusOK || got.ID == nil || got.ID[1] != 'b' || got.When == nil || got.When.Day() != 2 {
		t.Fatalf("%d %s %+v", w.Code, w.Body, got)
	}
	if w := send(r, http.MethodGet, "/x?when=yesterday", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// The specification says what the extractor reads.
func TestAParameterThatReadsItselfIsAString(t *testing.T) {
	gen := openapi.New("t", "1")
	espresso.OpenAPI(gen).Get("/x/{id}", func(context.Context, *extractor.Path[at]) (espresso.Text, error) {
		return espresso.Text{}, nil
	})
	params := gen.Spec().Paths["/x/{id}"].Get.Parameters
	if len(params) == 0 || params[0].Schema.Type != "string" {
		t.Fatalf("%+v", params)
	}
}

type at struct {
	ID   uid       `path:"id"`
	When time.Time `query:"when"`
}

func TestATextTypeIsReadAndDocumented(t *testing.T) {
	var got uid
	r := espresso.Portafilter()
	r.Get("/x/{id}", espresso.Doppio(func(_ context.Context, p *extractor.Path[at]) (espresso.Text, error) {
		got = p.Data.ID
		return espresso.Text{Body: "ok"}, nil
	}))
	if w := send(r, http.MethodGet, "/x/ab", ""); w.Code != http.StatusOK || got[0] != 'a' || got[1] != 'b' {
		t.Fatalf("%d %s %v", w.Code, w.Body, got)
	}
	if w := send(r, http.MethodGet, "/x/abc", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
