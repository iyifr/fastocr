package handler

import (
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"github.com/iyifr/fastocr/internal/ocr"
	"github.com/valyala/fasthttp"
)

type generalResp struct {
	status int
	cache  string
	timing string
	result ocr.LinesResult
}

// postGeneral calls /ocr/general as the given user, the way the auth gate
// would hand the request over.
func postGeneral(t *testing.T, h *Handler, user string, image []byte) generalResp {
	t.Helper()
	var ctx fasthttp.RequestCtx
	ctx.Request.Header.SetMethod("POST")
	ctx.Request.SetRequestURI("/ocr/general")
	ctx.Request.Header.SetContentType("application/json")
	ctx.Request.SetBodyString(`{"image":"` + base64.StdEncoding.EncodeToString(image) + `"}`)
	if user != "" {
		ctx.SetUserValue("user_id", user)
	}
	h.Route(&ctx)
	r := generalResp{
		status: ctx.Response.StatusCode(),
		cache:  string(ctx.Response.Header.Peek("X-Cache")),
		timing: string(ctx.Response.Header.Peek("Server-Timing")),
	}
	if err := json.Unmarshal(ctx.Response.Body(), &r.result); err != nil {
		t.Fatalf("json: %v (%s)", err, ctx.Response.Body())
	}
	return r
}

// waitCached waits for the background store after a MISS.
func waitCached(t *testing.T, h *Handler, user string, image []byte) {
	t.Helper()
	k := keyFor(user, image)
	for i := 0; i < 200; i++ {
		if _, ok := h.cache.get(k); ok {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("result was never cached")
}

func TestGeneralOCRRepeatImageIsServedFromCache(t *testing.T) {
	fp := &fakeProcessor{lines: ocr.LinesResult{Lines: []string{"CORNER BAKERY", "Total 12.50"}, ContentOK: true}}
	h := New(fp, nil)
	img := []byte("receipt-bytes")

	first := postGeneral(t, h, "usr_a", img)
	if first.status != 200 || first.cache != "MISS" || first.timing == "" {
		t.Fatalf("first: %+v", first)
	}
	waitCached(t, h, "usr_a", img)
	second := postGeneral(t, h, "usr_a", img)
	if second.status != 200 || second.cache != "HIT" {
		t.Fatalf("second: %+v", second)
	}
	if fp.linesN != 1 {
		t.Fatalf("OCR ran %d times, want 1", fp.linesN)
	}
	if len(second.result.Lines) != 2 || second.result.Lines[0] != "CORNER BAKERY" || !second.result.ContentOK {
		t.Fatalf("cached result differs: %+v", second.result)
	}

	if r := postGeneral(t, h, "usr_a", []byte("other-image")); r.cache != "MISS" || fp.linesN != 2 {
		t.Fatalf("different image should run OCR: %+v, runs=%d", r, fp.linesN)
	}
}

func TestGeneralOCRCacheIsPerUser(t *testing.T) {
	fp := &fakeProcessor{lines: ocr.LinesResult{Lines: []string{"x"}, ContentOK: true}}
	h := New(fp, nil)
	img := []byte("shared-file")
	postGeneral(t, h, "usr_a", img)
	waitCached(t, h, "usr_a", img)
	if r := postGeneral(t, h, "usr_b", img); r.cache != "MISS" || fp.linesN != 2 {
		t.Fatalf("another user's upload must not hit: %+v, runs=%d", r, fp.linesN)
	}
}

func TestGeneralOCRFailuresAreNotCached(t *testing.T) {
	fp := &fakeProcessor{lines: ocr.LinesResult{Lines: []string{}, Error: "failed to decode image"}}
	h := New(fp, nil)
	img := []byte("not-an-image")
	postGeneral(t, h, "usr_a", img)
	time.Sleep(20 * time.Millisecond)
	if r := postGeneral(t, h, "usr_a", img); r.cache != "MISS" || fp.linesN != 2 {
		t.Fatalf("failed result was cached: %+v, runs=%d", r, fp.linesN)
	}
}

func TestResultCacheEvictsLeastRecentlyUsedAndExpires(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	one := ocr.LinesResult{Lines: []string{"0123456789"}}
	entry := int64(len(cacheKey{})) + 96 + 10 + 16
	c := newResultCache(2*entry, time.Hour)
	c.now = func() time.Time { return now }
	a, b, d := keyFor("u", []byte("a")), keyFor("u", []byte("b")), keyFor("u", []byte("d"))

	c.put(a, one)
	c.put(b, one)
	c.get(a) // a is now more recent than b
	c.put(d, one)
	if _, ok := c.get(b); ok {
		t.Fatal("least recently used entry survived eviction")
	}
	if _, ok := c.get(a); !ok {
		t.Fatal("recently used entry was evicted")
	}
	if c.size > c.maxBytes {
		t.Fatalf("size %d over budget %d", c.size, c.maxBytes)
	}

	now = now.Add(time.Hour)
	if _, ok := c.get(a); ok {
		t.Fatal("expired entry was served")
	}
}

func TestResultCacheReturnsIndependentCopies(t *testing.T) {
	c := newResultCache(1<<20, time.Hour)
	k := keyFor("u", []byte("img"))
	c.put(k, ocr.LinesResult{Lines: []string{"original"}})
	got, _ := c.get(k)
	got.Lines[0] = "mutated"
	if again, _ := c.get(k); again.Lines[0] != "original" {
		t.Fatalf("cache entry was mutated through a returned result: %q", again.Lines[0])
	}
}
