package account

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/valyala/fasthttp"
)

// flushLogs writes whatever the gate queued, as Run does every second.
func (h *harness) flushLogs() {
	h.t.Helper()
	var batch []RequestLog
	for {
		select {
		case l := <-h.svc.logs:
			batch = append(batch, l)
			continue
		default:
		}
		break
	}
	if len(batch) > 0 {
		if err := h.store.InsertRequestLogs(context.Background(), batch); err != nil {
			h.t.Fatal(err)
		}
	}
}

func (h *harness) requests(cookie, query string) []map[string]any {
	h.t.Helper()
	r := h.do("GET", "/v1/requests"+query, "", cookie, "")
	if r.status != 200 {
		h.t.Fatalf("list requests: %d %v", r.status, r.body)
	}
	out := []map[string]any{}
	for _, v := range r.body["requests"].([]any) {
		out = append(out, v.(map[string]any))
	}
	return out
}

func TestRequestLogRecordsOutcomes(t *testing.T) {
	h := newHarness(t)
	h.svc.next = func(ctx *fasthttp.RequestCtx) {
		h.clock = h.clock.Add(120 * time.Millisecond)
		if string(ctx.Path()) == "/ocr/general" {
			ctx.SetStatusCode(200)
			ctx.SetBodyString(`{"lines":["a","b","c"],"content_ok":true}`)
			return
		}
		ctx.SetStatusCode(422)
		ctx.SetBodyString(`{"detail":"could not decode image"}`)
	}
	cookie := h.signIn("logs@example.com")
	keyID, secret := h.newKey(cookie)

	var ctx fasthttp.RequestCtx
	ctx.Request.Header.SetMethod("POST")
	ctx.Request.SetRequestURI("/ocr/general")
	ctx.Request.Header.Set("Authorization", "Bearer "+secret)
	ctx.Request.Header.SetUserAgent("curl/8.7.1")
	ctx.Request.Header.SetContentType("application/json")
	ctx.Request.SetBodyString(`{"image":"aGVsbG8="}`)
	h.svc.Handle(&ctx)
	if got := string(ctx.Response.Header.Peek("X-Request-Id")); len(got) != 20 {
		t.Fatalf("X-Request-Id = %q", got)
	}
	reqID := string(ctx.Response.Header.Peek("X-Request-Id"))

	h.do("POST", "/document/ocr", `{}`, "", "Bearer "+secret)
	h.flushLogs()

	logs := h.requests(cookie, "")
	if len(logs) != 2 {
		t.Fatalf("got %d logs, want 2: %v", len(logs), logs)
	}
	failed, ok := logs[0], logs[1] // newest first
	if failed["path"] != "/document/ocr" || failed["status"] != float64(422) || failed["error"] != "could not decode image" {
		t.Fatalf("failed request logged as %v", failed)
	}
	if ok["id"] != reqID || ok["status"] != float64(200) || ok["lines"] != float64(3) || ok["duration_ms"] != float64(120) ||
		ok["user_agent"] != "curl/8.7.1" || ok["content_type"] != "application/json" || ok["key_id"] != keyID || ok["key_name"] != "ci" ||
		ok["req_bytes"] != float64(len(`{"image":"aGVsbG8="}`)) || ok["method"] != "POST" {
		t.Fatalf("successful request logged as %v", ok)
	}

	// Live tail: only rows newer than the cursor.
	if tail := h.requests(cookie, fmt.Sprintf("?after=%v", failed["seq"])); len(tail) != 0 {
		t.Fatalf("after newest seq returned %d rows", len(tail))
	}
	if older := h.requests(cookie, fmt.Sprintf("?before=%v", failed["seq"])); len(older) != 1 || older[0]["id"] != reqID {
		t.Fatalf("before cursor returned %v", older)
	}
}

func TestRequestLogIsPrivateAndFilterable(t *testing.T) {
	h := newHarness(t)
	alice := h.signIn("alice@example.com")
	bob := h.signIn("bob@example.com")
	_, aliceSecret := h.newKey(alice)
	bobKey1, bobSecret1 := h.newKey(bob)
	_, bobSecret2 := h.newKey(bob)

	h.do("POST", "/ocr/general", `{}`, "", "Bearer "+aliceSecret)
	h.do("POST", "/ocr/general", `{}`, "", "Bearer "+bobSecret1)
	h.do("POST", "/ocr/general", `{}`, "", "Bearer "+bobSecret2)
	h.flushLogs()

	if got := h.requests(alice, ""); len(got) != 1 {
		t.Fatalf("alice sees %d requests, want only her own 1", len(got))
	}
	if got := h.requests(bob, "?key="+bobKey1); len(got) != 1 || got[0]["key_id"] != bobKey1 {
		t.Fatalf("key filter returned %v", got)
	}
	// Filtering by someone else's key id leaks nothing.
	if got := h.requests(alice, "?key="+bobKey1); len(got) != 0 {
		t.Fatalf("alice filtered by bob's key and got %v", got)
	}
	if r := h.do("GET", "/v1/requests", "", "", ""); r.status != 401 {
		t.Fatalf("no session: %d", r.status)
	}
	for _, q := range []string{"?limit=0", "?limit=201", "?after=-1", "?before=x", "?key=nothex"} {
		if r := h.do("GET", "/v1/requests"+q, "", alice, ""); r.status != 400 {
			t.Fatalf("%s: status %d, want 400", q, r.status)
		}
	}
}

func TestRateLimitedRequestsAreLogged(t *testing.T) {
	h := newHarness(t)
	cookie := h.signIn("burst@example.com")
	_, secret := h.newKey(cookie)
	for i := 0; i < h.svc.cfg.KeyBurst+1; i++ {
		h.do("POST", "/ocr/general", `{}`, "", "Bearer "+secret)
	}
	h.flushLogs()
	logs := h.requests(cookie, "?limit=1")
	if len(logs) != 1 || logs[0]["status"] != float64(429) || logs[0]["error"] != "rate_limited: too many requests, slow down" {
		t.Fatalf("newest log = %v", logs)
	}
}

func TestUnknownKeysAreNotLogged(t *testing.T) {
	h := newHarness(t)
	h.do("POST", "/ocr/general", `{}`, "", "Bearer focr_live_0123456789abcdef_"+fmt.Sprintf("%064d", 0))
	if n := len(h.svc.logs); n != 0 {
		t.Fatalf("queued %d logs for an unknown key", n)
	}
}

func TestOCRRoutesAllowCrossOriginBearerCalls(t *testing.T) {
	h := newHarness(t)
	var pre fasthttp.RequestCtx
	pre.Request.Header.SetMethod("OPTIONS")
	pre.Request.SetRequestURI("/ocr/general/upload")
	pre.Request.Header.Set("Origin", "https://example.com")
	pre.Request.Header.Set("Access-Control-Request-Method", "POST")
	h.svc.Handle(&pre)
	if pre.Response.StatusCode() != 204 || h.ocrHits != 0 {
		t.Fatalf("preflight: status %d, ocr hits %d", pre.Response.StatusCode(), h.ocrHits)
	}
	if got := string(pre.Response.Header.Peek("Access-Control-Allow-Headers")); !strings.Contains(got, "Authorization") {
		t.Fatalf("preflight must allow the Authorization header, got %q", got)
	}
	if pre.Response.Header.Peek("Access-Control-Allow-Credentials") != nil {
		t.Fatal("OCR routes must not allow credentials")
	}

	cookie := h.signIn("cors@example.com")
	_, secret := h.newKey(cookie)
	var ctx fasthttp.RequestCtx
	ctx.Request.Header.SetMethod("POST")
	ctx.Request.SetRequestURI("/ocr/general")
	ctx.Request.Header.Set("Authorization", "Bearer "+secret)
	h.svc.Handle(&ctx)
	if ctx.Response.StatusCode() != 200 || string(ctx.Response.Header.Peek("Access-Control-Allow-Origin")) != "*" {
		t.Fatalf("POST: status %d, ACAO %q", ctx.Response.StatusCode(), ctx.Response.Header.Peek("Access-Control-Allow-Origin"))
	}
	if !strings.Contains(string(ctx.Response.Header.Peek("Access-Control-Expose-Headers")), "Server-Timing") {
		t.Fatal("Server-Timing must be readable cross-origin")
	}

	if r := h.do("OPTIONS", "/v1/me", "", "", ""); r.status == 204 {
		t.Fatal("session routes must not answer CORS preflights")
	}
}
