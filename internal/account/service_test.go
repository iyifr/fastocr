package account

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/valyala/fasthttp"
)

type captureMailer struct {
	mu    sync.Mutex
	codes map[string]string
}

func (m *captureMailer) SendCode(_ context.Context, email, code string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.codes[email] = code
	return nil
}

func (m *captureMailer) code(email string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.codes[email]
}

type harness struct {
	t       *testing.T
	svc     *Service
	store   *Store
	mail    *captureMailer
	clock   time.Time
	ocrHits int
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	store, err := OpenStore(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	h := &harness{t: t, store: store, mail: &captureMailer{codes: map[string]string{}}, clock: time.Unix(1_800_000_000, 0)}
	now := func() time.Time { return h.clock }
	store.now = now
	h.svc = NewService(store, h.mail, Config{Secret: []byte(strings.Repeat("s", 32))}, func(ctx *fasthttp.RequestCtx) {
		h.ocrHits++
		ctx.SetStatusCode(200)
		ctx.SetBodyString(`{"text":"ok"}`)
	})
	h.svc.now = now
	for _, l := range []*Limiter{h.svc.startPerEmail, h.svc.startPerIP, h.svc.startGlobal, h.svc.verifyPerIP, h.svc.keyLimiter} {
		l.now = now
	}
	return h
}

type resp struct {
	status int
	body   map[string]any
	cookie string
}

func (h *harness) do(method, path, body, cookie, auth string) resp {
	h.t.Helper()
	var ctx fasthttp.RequestCtx
	ctx.Request.Header.SetMethod(method)
	ctx.Request.SetRequestURI(path)
	if body != "" {
		ctx.Request.Header.SetContentType("application/json")
		ctx.Request.SetBodyString(body)
	}
	if cookie != "" {
		ctx.Request.Header.SetCookie(sessionCookie, cookie)
	}
	if auth != "" {
		ctx.Request.Header.Set("Authorization", auth)
	}
	h.svc.Handle(&ctx)
	r := resp{status: ctx.Response.StatusCode()}
	if b := ctx.Response.Body(); len(b) > 0 && strings.HasPrefix(string(ctx.Response.Header.ContentType()), "application/json") {
		_ = json.Unmarshal(b, &r.body)
	}
	ctx.Response.Header.VisitAllCookie(func(k, v []byte) {
		if string(k) == sessionCookie {
			var c fasthttp.Cookie
			_ = c.ParseBytes(v)
			r.cookie = string(c.Value())
		}
	})
	return r
}

func (h *harness) signIn(email string) string {
	h.t.Helper()
	if r := h.do("POST", "/v1/auth/start", `{"email":"`+email+`"}`, "", ""); r.status != 200 {
		h.t.Fatalf("start: %d %v", r.status, r.body)
	}
	r := h.do("POST", "/v1/auth/verify", `{"email":"`+email+`","code":"`+h.mail.code(strings.ToLower(email))+`"}`, "", "")
	if r.status != 200 || r.cookie == "" {
		h.t.Fatalf("verify: %d %v", r.status, r.body)
	}
	return r.cookie
}

func (h *harness) newKey(cookie string) (id, secret string) {
	h.t.Helper()
	r := h.do("POST", "/v1/keys", `{"name":"ci"}`, cookie, "")
	if r.status != 201 {
		h.t.Fatalf("create key: %d %v", r.status, r.body)
	}
	return r.body["key"].(map[string]any)["id"].(string), r.body["secret"].(string)
}

func TestSignInKeyAndOCRFlow(t *testing.T) {
	h := newHarness(t)

	if r := h.do("POST", "/ocr/general", `{}`, "", ""); r.status != 401 || r.body["error"] != "missing_api_key" {
		t.Fatalf("no key: want 401 missing_api_key, got %d %v", r.status, r.body)
	}

	cookie := h.signIn("Ada@Example.com")
	me := h.do("GET", "/v1/me", "", cookie, "")
	if me.status != 200 || me.body["user"].(map[string]any)["email"] != "ada@example.com" {
		t.Fatalf("me: %d %v", me.status, me.body)
	}

	_, secret := h.newKey(cookie)
	if !strings.HasPrefix(secret, keyPrefix) {
		t.Fatalf("secret %q lacks prefix", secret)
	}
	if r := h.do("POST", "/ocr/general", `{}`, "", "Bearer "+secret); r.status != 200 || h.ocrHits != 1 {
		t.Fatalf("valid key: got %d, ocr hits %d", r.status, h.ocrHits)
	}
	tampered := secret[:len(secret)-1] + map[bool]string{true: "0", false: "1"}[secret[len(secret)-1] != '0']
	if r := h.do("POST", "/ocr/general", `{}`, "", "Bearer "+tampered); r.status != 401 || r.body["error"] != "invalid_api_key" {
		t.Fatalf("tampered key: want 401 invalid_api_key, got %d %v", r.status, r.body)
	}
	if h.ocrHits != 1 {
		t.Fatalf("rejected requests reached OCR: hits=%d", h.ocrHits)
	}

	// Signing in again with the same email reuses the account.
	again := h.signIn("ada@example.com")
	if r := h.do("GET", "/v1/keys", "", again, ""); len(r.body["keys"].([]any)) != 1 {
		t.Fatalf("second sign-in should see the same key, got %v", r.body)
	}
}

func TestRevokedKeyIsRejectedImmediately(t *testing.T) {
	h := newHarness(t)
	cookie := h.signIn("a@example.com")
	id, secret := h.newKey(cookie)
	if r := h.do("POST", "/ocr", `{}`, "", "Bearer "+secret); r.status != 200 {
		t.Fatalf("warm cache: %d", r.status)
	}
	if r := h.do("DELETE", "/v1/keys/"+id, "", cookie, ""); r.status != 204 {
		t.Fatalf("revoke: %d %v", r.status, r.body)
	}
	if r := h.do("POST", "/ocr", `{}`, "", "Bearer "+secret); r.status != 401 {
		t.Fatalf("revoked key: want 401, got %d", r.status)
	}
}

func TestUserCannotRevokeAnotherUsersKey(t *testing.T) {
	h := newHarness(t)
	id, secret := h.newKey(h.signIn("owner@example.com"))
	other := h.signIn("other@example.com")
	if r := h.do("DELETE", "/v1/keys/"+id, "", other, ""); r.status != 404 {
		t.Fatalf("cross-user revoke: want 404, got %d", r.status)
	}
	if r := h.do("POST", "/ocr", `{}`, "", "Bearer "+secret); r.status != 200 {
		t.Fatalf("owner key should still work, got %d", r.status)
	}
}

func TestCodeLocksAfterMaxAttempts(t *testing.T) {
	h := newHarness(t)
	h.do("POST", "/v1/auth/start", `{"email":"a@example.com"}`, "", "")
	good := h.mail.code("a@example.com")
	wrong := "000000"
	if good == wrong {
		wrong = "111111"
	}
	for i := 0; i < maxCodeAttempts; i++ {
		if r := h.do("POST", "/v1/auth/verify", `{"email":"a@example.com","code":"`+wrong+`"}`, "", ""); r.status != 400 {
			t.Fatalf("attempt %d: want 400, got %d", i, r.status)
		}
	}
	if r := h.do("POST", "/v1/auth/verify", `{"email":"a@example.com","code":"`+good+`"}`, "", ""); r.status != 400 {
		t.Fatalf("correct code after lockout should fail, got %d", r.status)
	}
}

func TestExpiredCodeFails(t *testing.T) {
	h := newHarness(t)
	h.do("POST", "/v1/auth/start", `{"email":"a@example.com"}`, "", "")
	h.clock = h.clock.Add(codeTTL + time.Second)
	r := h.do("POST", "/v1/auth/verify", `{"email":"a@example.com","code":"`+h.mail.code("a@example.com")+`"}`, "", "")
	if r.status != 400 {
		t.Fatalf("expired code: want 400, got %d", r.status)
	}
}

func TestResendIsThrottled(t *testing.T) {
	h := newHarness(t)
	h.do("POST", "/v1/auth/start", `{"email":"a@example.com"}`, "", "")
	if r := h.do("POST", "/v1/auth/start", `{"email":"a@example.com"}`, "", ""); r.status != 429 {
		t.Fatalf("immediate resend: want 429, got %d", r.status)
	}
	h.clock = h.clock.Add(codeResendGap)
	if r := h.do("POST", "/v1/auth/start", `{"email":"a@example.com"}`, "", ""); r.status != 200 {
		t.Fatalf("resend after gap: want 200, got %d", r.status)
	}
}

func TestSessionRoutesRejectNonJSON(t *testing.T) {
	h := newHarness(t)
	cookie := h.signIn("a@example.com")
	var ctx fasthttp.RequestCtx
	ctx.Request.Header.SetMethod("POST")
	ctx.Request.SetRequestURI("/v1/keys")
	ctx.Request.Header.SetContentType("application/x-www-form-urlencoded")
	ctx.Request.Header.SetCookie(sessionCookie, cookie)
	ctx.Request.SetBodyString("name=evil")
	h.svc.Handle(&ctx)
	if ctx.Response.StatusCode() != 415 {
		t.Fatalf("form post: want 415, got %d", ctx.Response.StatusCode())
	}
}

func TestInvalidEmailsRejected(t *testing.T) {
	h := newHarness(t)
	for _, e := range []string{"", "nope", "a@b", "Ada <a@example.com>", "a@example.com\r\nBcc: x@y.z"} {
		b, _ := json.Marshal(map[string]string{"email": e})
		if r := h.do("POST", "/v1/auth/start", string(b), "", ""); r.status != 400 {
			t.Errorf("email %q: want 400, got %d", e, r.status)
		}
	}
}

func TestLogoutEndsSession(t *testing.T) {
	h := newHarness(t)
	cookie := h.signIn("a@example.com")
	if r := h.do("POST", "/v1/auth/logout", "", cookie, ""); r.status != 204 {
		t.Fatalf("logout: %d", r.status)
	}
	if r := h.do("GET", "/v1/me", "", cookie, ""); r.status != 401 {
		t.Fatalf("me after logout: want 401, got %d", r.status)
	}
}

func TestPerKeyRateLimit(t *testing.T) {
	h := newHarness(t)
	_, secret := h.newKey(h.signIn("a@example.com"))
	for i := 0; i < h.svc.cfg.KeyBurst; i++ {
		if r := h.do("POST", "/ocr", `{}`, "", "Bearer "+secret); r.status != 200 {
			t.Fatalf("request %d within burst: %d", i, r.status)
		}
	}
	if r := h.do("POST", "/ocr", `{}`, "", "Bearer "+secret); r.status != 429 {
		t.Fatalf("over burst: want 429, got %d", r.status)
	}
	h.clock = h.clock.Add(time.Second)
	if r := h.do("POST", "/ocr", `{}`, "", "Bearer "+secret); r.status != 200 {
		t.Fatalf("after refill: want 200, got %d", r.status)
	}
}

func TestPublicRoutesNeedNoKey(t *testing.T) {
	h := newHarness(t)
	for _, p := range []string{"/", "/docs", "/openapi.json"} {
		if r := h.do("GET", p, "", "", ""); r.status != 200 {
			t.Errorf("%s: want 200, got %d", p, r.status)
		}
	}
}
