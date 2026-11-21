package account

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"math/big"
	"net/mail"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/valyala/fasthttp"
)

const (
	keyPrefix     = "focr_live_"
	sessionCookie = "fastocr_session"
	keyCacheTTL   = 60 * time.Second
	codeResendGap = 60 * time.Second
	dbTimeout     = 5 * time.Second
)

// ocrPaths require an API key. Everything else not under /v1/ is public.
var ocrPaths = map[string]bool{
	"/ocr": true, "/ocr/upload": true, "/ocr/quality": true,
	"/ocr/general": true, "/ocr/general/upload": true, "/document/ocr": true,
}

type Config struct {
	Secret         []byte // HMAC key for sign-in codes
	InsecureCookie bool   // allow the session cookie over plain HTTP (local dev)
	KeyRatePerSec  float64
	KeyBurst       int
}

// Service is the auth gateway in front of the OCR handler.
type Service struct {
	store  *Store
	mailer Mailer
	cfg    Config
	next   fasthttp.RequestHandler

	startPerEmail *Limiter
	startPerIP    *Limiter
	startGlobal   *Limiter
	verifyPerIP   *Limiter
	keyLimiter    *Limiter

	cacheMu sync.Mutex
	cache   map[string]cachedKey

	usage chan string
	logs  chan RequestLog
	now   func() time.Time
}

type cachedKey struct {
	rec     keyRecord
	missing bool
	expires time.Time
}

func NewService(store *Store, mailer Mailer, cfg Config, next fasthttp.RequestHandler) *Service {
	if cfg.KeyRatePerSec <= 0 {
		cfg.KeyRatePerSec = 10
	}
	if cfg.KeyBurst <= 0 {
		cfg.KeyBurst = 20
	}
	return &Service{
		store:         store,
		mailer:        mailer,
		cfg:           cfg,
		next:          next,
		startPerEmail: PerHour(5),
		startPerIP:    PerHour(30),
		startGlobal:   PerHour(500),
		verifyPerIP:   PerHour(60),
		keyLimiter:    NewLimiter(cfg.KeyRatePerSec, cfg.KeyBurst),
		cache:         map[string]cachedKey{},
		usage:         make(chan string, 8192),
		logs:          make(chan RequestLog, 8192),
		now:           time.Now,
	}
}

// Run flushes usage counters and request logs, and purges expired rows,
// until ctx is done.
func (s *Service) Run(ctx context.Context) {
	flush := time.NewTicker(5 * time.Second)
	logTick := time.NewTicker(time.Second)
	purge := time.NewTicker(time.Hour)
	defer flush.Stop()
	defer logTick.Stop()
	defer purge.Stop()
	counts := map[string]int64{}
	var pending []RequestLog
	writeLogs := func() {
		if len(pending) == 0 {
			return
		}
		wctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.store.InsertRequestLogs(wctx, pending); err != nil {
			log.Printf("[auth] request log flush failed (%d dropped): %v", len(pending), err)
		}
		pending = pending[:0]
	}
	write := func() {
		if len(counts) == 0 {
			return
		}
		wctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.store.AddUsage(wctx, counts, s.now()); err != nil {
			log.Printf("[auth] usage flush failed: %v", err)
			return
		}
		counts = map[string]int64{}
	}
	for {
		select {
		case id := <-s.usage:
			counts[id]++
		case l := <-s.logs:
			pending = append(pending, l)
			if len(pending) >= requestLogBatchMax {
				writeLogs()
			}
		case <-logTick.C:
			writeLogs()
		case <-flush.C:
			write()
		case <-purge.C:
			if err := s.store.PurgeExpired(ctx); err != nil {
				log.Printf("[auth] purge failed: %v", err)
			}
		case <-ctx.Done():
			for drained := false; !drained; {
				select {
				case l := <-s.logs:
					pending = append(pending, l)
				default:
					drained = true
				}
			}
			writeLogs()
			write()
			return
		}
	}
}

func (s *Service) Handle(ctx *fasthttp.RequestCtx) {
	path := string(ctx.Path())
	switch {
	case strings.HasPrefix(path, "/v1/"):
		c, cancel := context.WithTimeout(context.Background(), dbTimeout)
		defer cancel()
		s.routeV1(ctx, c, path)
	case ocrPaths[path]:
		if allowCORS(ctx) {
			return
		}
		c, cancel := context.WithTimeout(context.Background(), dbTimeout)
		defer cancel()
		s.gateOCR(ctx, c)
	default:
		s.next(ctx)
	}
}

func (s *Service) routeV1(ctx *fasthttp.RequestCtx, c context.Context, path string) {
	method := string(ctx.Method())
	switch {
	case path == "/v1/auth/start" && method == "POST":
		s.authStart(ctx, c)
	case path == "/v1/auth/verify" && method == "POST":
		s.authVerify(ctx, c)
	case path == "/v1/auth/logout" && method == "POST":
		s.authLogout(ctx, c)
	case path == "/v1/me" && method == "GET":
		if u, ok := s.requireSession(ctx, c); ok {
			writeJSON(ctx, 200, map[string]any{"user": u})
		}
	case path == "/v1/keys" && method == "GET":
		s.listKeys(ctx, c)
	case path == "/v1/keys" && method == "POST":
		s.createKey(ctx, c)
	case path == "/v1/requests" && method == "GET":
		s.listRequests(ctx, c)
	case strings.HasPrefix(path, "/v1/keys/") && method == "DELETE":
		s.revokeKey(ctx, c, strings.TrimPrefix(path, "/v1/keys/"))
	default:
		writeError(ctx, 404, "not_found", "no such route")
	}
}

// --- sign-in ---

func (s *Service) authStart(ctx *fasthttp.RequestCtx, c context.Context) {
	var req struct {
		Email string `json:"email"`
	}
	if !decodeJSON(ctx, &req) {
		return
	}
	email, ok := normalizeEmail(req.Email)
	if !ok {
		writeError(ctx, 400, "invalid_email", "enter a valid email address")
		return
	}
	if !s.allow(ctx, s.startPerIP, "ip:"+clientIP(ctx)) ||
		!s.allow(ctx, s.startPerEmail, email) ||
		!s.allow(ctx, s.startGlobal, "global") {
		return
	}
	last, err := s.store.LastCodeSentAt(c, email)
	if err != nil {
		internalError(ctx, "load code", err)
		return
	}
	if wait := codeResendGap - s.now().Sub(last); wait > 0 {
		rateLimited(ctx, wait)
		return
	}

	code, err := randomCode()
	if err != nil {
		internalError(ctx, "generate code", err)
		return
	}
	if err := s.store.PutCode(c, email, s.hashCode(email, code)); err != nil {
		internalError(ctx, "store code", err)
		return
	}
	sendCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := s.mailer.SendCode(sendCtx, email, code); err != nil {
		log.Printf("[auth] send code failed: %v", err)
		_ = s.store.DeleteCode(c, email)
		writeError(ctx, 502, "email_send_failed", "could not send the sign-in email, try again shortly")
		return
	}
	writeJSON(ctx, 200, map[string]any{"ok": true})
}

func (s *Service) authVerify(ctx *fasthttp.RequestCtx, c context.Context) {
	var req struct {
		Email string `json:"email"`
		Code  string `json:"code"`
	}
	if !decodeJSON(ctx, &req) {
		return
	}
	if !s.allow(ctx, s.verifyPerIP, "ip:"+clientIP(ctx)) {
		return
	}
	email, ok := normalizeEmail(req.Email)
	code := strings.TrimSpace(req.Code)
	if !ok || len(code) != 6 || strings.Trim(code, "0123456789") != "" {
		writeError(ctx, 400, "invalid_code", "the code is wrong or has expired")
		return
	}
	userID, err := randomHex(12)
	if err != nil {
		internalError(ctx, "user id", err)
		return
	}
	user, err := s.store.ConsumeCode(c, email, s.hashCode(email, code), "usr_"+userID)
	if errors.Is(err, ErrInvalidCode) {
		writeError(ctx, 400, "invalid_code", "the code is wrong or has expired")
		return
	}
	if err != nil {
		internalError(ctx, "consume code", err)
		return
	}

	token, err := randomToken()
	if err != nil {
		internalError(ctx, "session token", err)
		return
	}
	if err := s.store.CreateSession(c, sha256Bytes(token), user.ID); err != nil {
		internalError(ctx, "create session", err)
		return
	}
	s.setSessionCookie(ctx, token, sessionTTL)
	writeJSON(ctx, 200, map[string]any{"user": user})
}

func (s *Service) authLogout(ctx *fasthttp.RequestCtx, c context.Context) {
	if token := ctx.Request.Header.Cookie(sessionCookie); len(token) > 0 {
		if err := s.store.DeleteSession(c, sha256Bytes(string(token))); err != nil {
			internalError(ctx, "delete session", err)
			return
		}
	}
	s.setSessionCookie(ctx, "", -1)
	ctx.SetStatusCode(204)
}

// --- API keys (dashboard, session auth) ---

func (s *Service) listKeys(ctx *fasthttp.RequestCtx, c context.Context) {
	u, ok := s.requireSession(ctx, c)
	if !ok {
		return
	}
	keys, err := s.store.ListKeys(c, u.ID)
	if err != nil {
		internalError(ctx, "list keys", err)
		return
	}
	writeJSON(ctx, 200, map[string]any{"keys": keys})
}

func (s *Service) createKey(ctx *fasthttp.RequestCtx, c context.Context) {
	u, ok := s.requireSession(ctx, c)
	if !ok {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if !decodeJSON(ctx, &req) {
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 64 {
		writeError(ctx, 400, "invalid_name", "name must be 1-64 characters")
		return
	}
	id, err := randomHex(8)
	if err != nil {
		internalError(ctx, "key id", err)
		return
	}
	secret, err := randomHex(32)
	if err != nil {
		internalError(ctx, "key secret", err)
		return
	}
	key, err := s.store.CreateKey(c, u.ID, id, name, sha256Bytes(secret))
	if errors.Is(err, ErrKeyLimit) {
		writeError(ctx, 409, "key_limit", fmt.Sprintf("you can have at most %d active keys", maxActiveKeys))
		return
	}
	if err != nil {
		internalError(ctx, "create key", err)
		return
	}
	writeJSON(ctx, 201, map[string]any{"key": key, "secret": keyPrefix + id + "_" + secret})
}

func (s *Service) revokeKey(ctx *fasthttp.RequestCtx, c context.Context, keyID string) {
	u, ok := s.requireSession(ctx, c)
	if !ok {
		return
	}
	err := s.store.RevokeKey(c, u.ID, keyID)
	if errors.Is(err, ErrNotFound) {
		writeError(ctx, 404, "not_found", "no such key")
		return
	}
	if err != nil {
		internalError(ctx, "revoke key", err)
		return
	}
	s.cacheMu.Lock()
	delete(s.cache, keyID)
	s.cacheMu.Unlock()
	ctx.SetStatusCode(204)
}

// --- data plane ---

// allowCORS lets browsers call the OCR routes straight from any origin. They
// authenticate with a Bearer key, never a cookie, so no credentials are allowed
// and the session routes under /v1/ stay same-origin. It reports whether the
// request was a preflight that has been fully answered.
func allowCORS(ctx *fasthttp.RequestCtx) bool {
	h := &ctx.Response.Header
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Access-Control-Expose-Headers", "X-Request-Id, X-Cache, Server-Timing, Retry-After")
	if !ctx.IsOptions() {
		return false
	}
	h.Set("Access-Control-Allow-Methods", "POST")
	h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
	h.Set("Access-Control-Max-Age", "86400")
	ctx.SetStatusCode(fasthttp.StatusNoContent)
	return true
}

func (s *Service) gateOCR(ctx *fasthttp.RequestCtx, c context.Context) {
	keyID, secret, ok := parseAPIKey(ctx.Request.Header.Peek("Authorization"))
	if !ok {
		ctx.Response.Header.Set("WWW-Authenticate", `Bearer realm="fastocr"`)
		writeError(ctx, 401, "missing_api_key", "send your key as 'Authorization: Bearer focr_live_...'")
		return
	}
	rec, found, err := s.lookupKey(c, keyID)
	if err != nil {
		internalError(ctx, "lookup key", err)
		return
	}
	if !found || rec.Revoked || subtle.ConstantTimeCompare(rec.SecretHash, sha256Bytes(secret)) != 1 {
		ctx.Response.Header.Set("WWW-Authenticate", `Bearer realm="fastocr", error="invalid_token"`)
		writeError(ctx, 401, "invalid_api_key", "the API key is invalid or revoked")
		return
	}
	reqID, err := randomHex(8)
	if err != nil {
		internalError(ctx, "request id", err)
		return
	}
	reqID = "req_" + reqID
	started := s.now()
	defer func() {
		ctx.Response.Header.Set("X-Request-Id", reqID)
		l := captureRequest(ctx, reqID, rec.UserID, keyID, started, s.now().Sub(started))
		select {
		case s.logs <- l:
		default: // never block a request on logging
		}
	}()
	if !s.allow(ctx, s.keyLimiter, keyID) {
		return
	}
	ctx.SetUserValue("user_id", rec.UserID)
	ctx.SetUserValue("api_key_id", keyID)
	select {
	case s.usage <- keyID:
	default: // never block a request on metering
	}
	s.next(ctx)
}

// --- request log (dashboard, session auth) ---

func (s *Service) listRequests(ctx *fasthttp.RequestCtx, c context.Context) {
	u, ok := s.requireSession(ctx, c)
	if !ok {
		return
	}
	args := ctx.QueryArgs()
	q := RequestQuery{KeyID: string(args.Peek("key")), Limit: 50}
	for name, dst := range map[string]*int64{"after": &q.After, "before": &q.Before} {
		if v := args.Peek(name); len(v) > 0 {
			n, err := strconv.ParseInt(string(v), 10, 64)
			if err != nil || n < 0 {
				writeError(ctx, 400, "invalid_query", name+" must be a non-negative integer")
				return
			}
			*dst = n
		}
	}
	if v := args.Peek("limit"); len(v) > 0 {
		n, err := strconv.Atoi(string(v))
		if err != nil || n < 1 || n > requestLogPageMax {
			writeError(ctx, 400, "invalid_query", fmt.Sprintf("limit must be 1-%d", requestLogPageMax))
			return
		}
		q.Limit = n
	}
	if q.KeyID != "" && (len(q.KeyID) != 16 || !isHex(q.KeyID)) {
		writeError(ctx, 400, "invalid_query", "key must be a 16-character key id")
		return
	}
	logs, err := s.store.ListRequests(c, u.ID, q)
	if err != nil {
		internalError(ctx, "list requests", err)
		return
	}
	writeJSON(ctx, 200, map[string]any{"requests": logs})
}

func (s *Service) lookupKey(ctx context.Context, keyID string) (keyRecord, bool, error) {
	now := s.now()
	s.cacheMu.Lock()
	c, ok := s.cache[keyID]
	s.cacheMu.Unlock()
	if ok && now.Before(c.expires) {
		return c.rec, !c.missing, nil
	}
	rec, err := s.store.lookupKey(ctx, keyID)
	missing := errors.Is(err, ErrNotFound)
	if err != nil && !missing {
		return keyRecord{}, false, err
	}
	s.cacheMu.Lock()
	if len(s.cache) > 100_000 {
		s.cache = map[string]cachedKey{}
	}
	s.cache[keyID] = cachedKey{rec: rec, missing: missing, expires: now.Add(keyCacheTTL)}
	s.cacheMu.Unlock()
	return rec, !missing, nil
}

// --- helpers ---

func (s *Service) requireSession(ctx *fasthttp.RequestCtx, c context.Context) (User, bool) {
	token := ctx.Request.Header.Cookie(sessionCookie)
	if len(token) == 0 {
		writeError(ctx, 401, "unauthenticated", "sign in first")
		return User{}, false
	}
	u, err := s.store.SessionUser(c, sha256Bytes(string(token)))
	if errors.Is(err, ErrNotFound) {
		s.setSessionCookie(ctx, "", -1)
		writeError(ctx, 401, "unauthenticated", "your session has expired, sign in again")
		return User{}, false
	}
	if err != nil {
		internalError(ctx, "load session", err)
		return User{}, false
	}
	return u, true
}

func (s *Service) setSessionCookie(ctx *fasthttp.RequestCtx, token string, ttl time.Duration) {
	c := fasthttp.AcquireCookie()
	defer fasthttp.ReleaseCookie(c)
	c.SetKey(sessionCookie)
	c.SetValue(token)
	c.SetPath("/")
	c.SetHTTPOnly(true)
	c.SetSecure(!s.cfg.InsecureCookie)
	c.SetSameSite(fasthttp.CookieSameSiteLaxMode)
	if ttl < 0 {
		c.SetMaxAge(-1)
	} else {
		c.SetMaxAge(int(ttl.Seconds()))
	}
	ctx.Response.Header.SetCookie(c)
}

func (s *Service) allow(ctx *fasthttp.RequestCtx, l *Limiter, key string) bool {
	ok, wait := l.Allow(key)
	if !ok {
		rateLimited(ctx, wait)
	}
	return ok
}

func (s *Service) hashCode(email, code string) []byte {
	m := hmac.New(sha256.New, s.cfg.Secret)
	m.Write([]byte(email + "\x00" + code))
	return m.Sum(nil)
}

// decodeJSON requires a JSON content type. Browsers cannot send that
// cross-site without a CORS preflight (which we never grant), so together
// with SameSite=Lax this blocks CSRF on the session routes.
func decodeJSON(ctx *fasthttp.RequestCtx, v any) bool {
	ct := string(ctx.Request.Header.ContentType())
	if !strings.HasPrefix(strings.ToLower(ct), "application/json") {
		writeError(ctx, 415, "unsupported_media_type", "send Content-Type: application/json")
		return false
	}
	if err := json.Unmarshal(ctx.PostBody(), v); err != nil {
		writeError(ctx, 400, "invalid_json", "request body is not valid JSON")
		return false
	}
	return true
}

func parseAPIKey(header []byte) (id, secret string, ok bool) {
	h := string(header)
	if len(h) < 7 || !strings.EqualFold(h[:7], "bearer ") {
		return "", "", false
	}
	rest, found := strings.CutPrefix(strings.TrimSpace(h[7:]), keyPrefix)
	if !found {
		return "", "", false
	}
	id, secret, found = strings.Cut(rest, "_")
	if !found || len(id) != 16 || len(secret) != 64 || !isHex(id) || !isHex(secret) {
		return "", "", false
	}
	return id, secret, true
}

func normalizeEmail(raw string) (string, bool) {
	e := strings.ToLower(strings.TrimSpace(raw))
	if len(e) > 254 {
		return "", false
	}
	addr, err := mail.ParseAddress(e)
	if err != nil || addr.Address != e || !strings.Contains(e[strings.LastIndex(e, "@"):], ".") {
		return "", false
	}
	return e, true
}

// clientIP uses Fly's edge header, which clients cannot spoof on Fly.
func clientIP(ctx *fasthttp.RequestCtx) string {
	if ip := ctx.Request.Header.Peek("Fly-Client-IP"); len(ip) > 0 {
		return string(ip)
	}
	return ctx.RemoteIP().String()
}

func keyPreview(id string) string { return keyPrefix + id + "_…" }

func randomCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func sha256Bytes(s string) []byte {
	sum := sha256.Sum256([]byte(s))
	return sum[:]
}

func isHex(s string) bool {
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func writeJSON(ctx *fasthttp.RequestCtx, status int, v any) {
	ctx.SetStatusCode(status)
	ctx.SetContentType("application/json")
	ctx.Response.Header.Set("Cache-Control", "no-store")
	_ = json.NewEncoder(ctx).Encode(v)
}

func writeError(ctx *fasthttp.RequestCtx, status int, code, message string) {
	writeJSON(ctx, status, map[string]string{"error": code, "message": message})
}

func rateLimited(ctx *fasthttp.RequestCtx, wait time.Duration) {
	secs := int(math.Ceil(wait.Seconds()))
	ctx.Response.Header.Set("Retry-After", strconv.Itoa(max(secs, 1)))
	writeError(ctx, 429, "rate_limited", "too many requests, slow down")
}

func internalError(ctx *fasthttp.RequestCtx, op string, err error) {
	log.Printf("[auth] %s: %v", op, err)
	writeError(ctx, 500, "internal_error", "something went wrong")
}
