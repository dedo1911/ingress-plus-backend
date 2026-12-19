package routes

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dedo1911/ingress-plus-backend/internal/gdpr/gdprtest"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
)

type gdprHarness struct {
	t   *testing.T
	app *tests.TestApp
	mux http.Handler
}

func newGDPRHarness(t *testing.T) *gdprHarness {
	t.Helper()
	app := gdprtest.NewApp(t, true)
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	RegisterGDPR(&core.ServeEvent{App: app, Router: router})
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	return &gdprHarness{t: t, app: app, mux: mux}
}

func (h *gdprHarness) userWithToken(username string) (*core.Record, string) {
	h.t.Helper()
	u := gdprtest.User(h.t, h.app, username)
	token, err := u.NewAuthToken()
	if err != nil {
		h.t.Fatal(err)
	}
	return u, token
}

func (h *gdprHarness) superuserToken() string {
	h.t.Helper()
	col, _ := h.app.FindCollectionByNameOrId(core.CollectionNameSuperusers)
	r := core.NewRecord(col)
	r.SetEmail("root@gdpr.test")
	r.SetPassword("1234567890")
	if err := h.app.Save(r); err != nil {
		h.t.Fatal(err)
	}
	token, _ := r.NewAuthToken()
	return token
}

func (h *gdprHarness) do(method, url, body, token string) *httptest.ResponseRecorder {
	h.t.Helper()
	req := httptest.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", token)
	}
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	return rec
}

func TestGDPRRequiresAUserAccount(t *testing.T) {
	h := newGDPRHarness(t)
	root := h.superuserToken()

	for _, r := range []struct{ method, url string }{
		{http.MethodGet, "/api/gdpr/export"},
		{http.MethodPost, "/api/gdpr/delete"},
	} {
		if rec := h.do(r.method, r.url, `{"confirm":"x"}`, ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s anonymous = %d, want 401", r.url, rec.Code)
		}
		if rec := h.do(r.method, r.url, `{"confirm":"x"}`, root); rec.Code != http.StatusForbidden {
			t.Errorf("%s superuser = %d, want 403", r.url, rec.Code)
		}
	}
}

func TestGDPRExportHeadersAndBody(t *testing.T) {
	h := newGDPRHarness(t)
	_, token := h.userWithToken("alice")

	rec := h.do(http.MethodGet, "/api/gdpr/export", "", token)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	for k, want := range map[string]string{
		"Cache-Control":          "private, no-store",
		"Vary":                   "Authorization",
		"X-Content-Type-Options": "nosniff",
	} {
		if got := rec.Header().Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/zip" {
		t.Errorf("Content-Type = %q", ct)
	}
	cd := rec.Header().Get("Content-Disposition")
	if !strings.HasPrefix(cd, `attachment; filename="ingress-plus-export-`) || !strings.HasSuffix(cd, `.zip"`) {
		t.Errorf("Content-Disposition = %q", cd)
	}
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatalf("body is not a zip: %v", err)
	}
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	if strings.Join(names, ",") != "report.html,data.json,data-dictionary.json" {
		t.Errorf("entries = %v", names)
	}
}

func TestGDPRDeleteRefusals(t *testing.T) {
	h := newGDPRHarness(t)
	u, token := h.userWithToken("alice")
	gdprtest.Plugin(t, h.app, u, "alice-plugin")

	for _, tc := range []struct{ name, body, code string }{
		{"empty body", ``, "confirm_mismatch"},
		{"empty confirm", `{"confirm":""}`, "confirm_mismatch"},
		{"wrong confirm", `{"confirm":"bob","deletePlugins":true}`, "confirm_mismatch"},
		{"plugins not acknowledged", `{"confirm":"alice"}`, "plugins_not_acknowledged"},
		{"plugins false", `{"confirm":"alice","deletePlugins":false}`, "plugins_not_acknowledged"},
		{"plugins truthy string", `{"confirm":"alice","deletePlugins":"true"}`, "plugins_not_acknowledged"},
		{"malformed json", `{"confirm":`, "invalid_body"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := h.do(http.MethodPost, "/api/gdpr/delete", tc.body, token)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"error":"`+tc.code+`"`) {
				t.Fatalf("got %d %s, want 400 %s", rec.Code, rec.Body, tc.code)
			}
			if _, err := h.app.FindRecordById("users", u.Id); err != nil {
				t.Fatalf("user was deleted: %v", err)
			}
		})
	}
}

func TestGDPRDeleteSucceedsAndInvalidatesTheToken(t *testing.T) {
	h := newGDPRHarness(t)
	u, token := h.userWithToken("alice")
	gdprtest.Plugin(t, h.app, u, "alice-plugin")

	rec := h.do(http.MethodPost, "/api/gdpr/delete", `{"confirm":"alice","deletePlugins":true}`, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	var body struct {
		Deleted        bool           `json:"deleted"`
		PluginsDeleted int            `json:"pluginsDeleted"`
		NL1331         int            `json:"nl1331VisitsDeleted"`
		NL1331Letters  int            `json:"nl1331LettersDeleted"`
		Mediagress     map[string]int `json:"mediagress"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || !body.Deleted || body.PluginsDeleted != 1 {
		t.Errorf("body = %s (%v)", rec.Body, err)
	}
	if body.NL1331 != 0 || body.NL1331Letters != 0 {
		t.Errorf("nl1331 counters = %d / %d, want 0", body.NL1331, body.NL1331Letters)
	}
	// Compared decoded, not as a substring: the response is a map and
	// PocketBase's JSON encoder does not keep key order stable, so a string
	// match failed at random in CI.
	if want := map[string]int{"playersDeleted": 0, "mediasAnonymised": 0, "uploadsDeleted": 0}; !maps.Equal(body.Mediagress, want) {
		t.Errorf("mediagress counters = %v, want %v", body.Mediagress, want)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q", got)
	}
	if rec := h.do(http.MethodGet, "/api/gdpr/export", "", token); rec.Code != http.StatusUnauthorized {
		t.Errorf("token after delete = %d, want 401", rec.Code)
	}
}

// Admins serve emailed requests by impersonating the agent, which yields a
// static token rather than a login token. It must work, and die with the user.
func TestGDPRAcceptsImpersonationToken(t *testing.T) {
	h := newGDPRHarness(t)
	u, _ := h.userWithToken("alice")
	token, err := u.NewStaticAuthToken(time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	if rec := h.do(http.MethodGet, "/api/gdpr/export", "", token); rec.Code != http.StatusOK {
		t.Fatalf("export = %d: %s", rec.Code, rec.Body)
	}
	if rec := h.do(http.MethodPost, "/api/gdpr/delete", `{"confirm":"alice"}`, token); rec.Code != http.StatusOK {
		t.Fatalf("delete = %d: %s", rec.Code, rec.Body)
	}
	if rec := h.do(http.MethodGet, "/api/gdpr/export", "", token); rec.Code != http.StatusUnauthorized {
		t.Errorf("reused token = %d, want 401", rec.Code)
	}
}

func TestGDPRDeleteFailureIs500WithoutDetails(t *testing.T) {
	h := newGDPRHarness(t)
	u, token := h.userWithToken("alice")
	h.app.OnRecordDelete("users").BindFunc(func(e *core.RecordEvent) error {
		return errors.New("secret driver text")
	})

	rec := h.do(http.MethodPost, "/api/gdpr/delete", `{"confirm":"alice"}`, token)
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), `"error":"delete_failed"`) {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "details") || strings.Contains(rec.Body.String(), "secret") {
		t.Errorf("5xx body leaks the error: %s", rec.Body)
	}
	if _, err := h.app.FindRecordById("users", u.Id); err != nil {
		t.Errorf("user was lost: %v", err)
	}
}
