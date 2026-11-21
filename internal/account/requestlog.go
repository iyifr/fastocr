package account

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/valyala/fasthttp"
)

const (
	requestLogTTL      = 30 * 24 * time.Hour
	requestLogMaxRows  = 500_000
	requestLogPageMax  = 200
	requestLogBatchMax = 256
)

const requestLogSchema = `
CREATE TABLE IF NOT EXISTS request_logs (
  seq          INTEGER PRIMARY KEY AUTOINCREMENT,
  id           TEXT NOT NULL,
  user_id      TEXT NOT NULL,
  key_id       TEXT NOT NULL,
  at_ms        INTEGER NOT NULL,
  method       TEXT NOT NULL,
  path         TEXT NOT NULL,
  status       INTEGER NOT NULL,
  duration_ms  INTEGER NOT NULL,
  req_bytes    INTEGER NOT NULL,
  resp_bytes   INTEGER NOT NULL,
  content_type TEXT NOT NULL,
  file_name    TEXT NOT NULL,
  ip           TEXT NOT NULL,
  user_agent   TEXT NOT NULL,
  error        TEXT NOT NULL,
  lines        INTEGER,
  pages        INTEGER
);
CREATE INDEX IF NOT EXISTS request_logs_user_seq ON request_logs(user_id, seq);
CREATE INDEX IF NOT EXISTS request_logs_key_seq ON request_logs(key_id, seq);
`

// RequestLog is one authenticated call to the OCR data plane.
type RequestLog struct {
	Seq         int64  `json:"seq"`
	ID          string `json:"id"`
	KeyID       string `json:"key_id"`
	KeyName     string `json:"key_name"`
	At          int64  `json:"at"` // unix milliseconds
	Method      string `json:"method"`
	Path        string `json:"path"`
	Status      int    `json:"status"`
	DurationMs  int64  `json:"duration_ms"`
	ReqBytes    int64  `json:"req_bytes"`
	RespBytes   int64  `json:"resp_bytes"`
	ContentType string `json:"content_type"`
	FileName    string `json:"file_name"`
	IP          string `json:"ip"`
	UserAgent   string `json:"user_agent"`
	Error       string `json:"error"`
	Lines       *int   `json:"lines"`
	Pages       *int   `json:"pages"`

	userID string
}

type RequestQuery struct {
	KeyID  string
	After  int64 // only rows with seq > After (live tail)
	Before int64 // only rows with seq < Before (older pages); 0 = no bound
	Limit  int
}

func (s *Store) InsertRequestLogs(ctx context.Context, logs []RequestLog) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO request_logs
		(id, user_id, key_id, at_ms, method, path, status, duration_ms, req_bytes, resp_bytes,
		 content_type, file_name, ip, user_agent, error, lines, pages)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, l := range logs {
		if _, err := stmt.ExecContext(ctx, l.ID, l.userID, l.KeyID, l.At, l.Method, l.Path, l.Status, l.DurationMs,
			l.ReqBytes, l.RespBytes, l.ContentType, l.FileName, l.IP, l.UserAgent, l.Error, nullInt(l.Lines), nullInt(l.Pages)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListRequests returns userID's requests newest first.
func (s *Store) ListRequests(ctx context.Context, userID string, q RequestQuery) ([]RequestLog, error) {
	where := []string{"r.user_id = ?", "r.seq > ?"}
	args := []any{userID, q.After}
	if q.Before > 0 {
		where = append(where, "r.seq < ?")
		args = append(args, q.Before)
	}
	if q.KeyID != "" {
		where = append(where, "r.key_id = ?")
		args = append(args, q.KeyID)
	}
	args = append(args, q.Limit)
	rows, err := s.db.QueryContext(ctx, `
		SELECT r.seq, r.id, r.key_id, COALESCE(k.name, ''), r.at_ms, r.method, r.path, r.status, r.duration_ms,
		       r.req_bytes, r.resp_bytes, r.content_type, r.file_name, r.ip, r.user_agent, r.error, r.lines, r.pages
		FROM request_logs r LEFT JOIN api_keys k ON k.id = r.key_id
		WHERE `+strings.Join(where, " AND ")+` ORDER BY r.seq DESC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RequestLog{}
	for rows.Next() {
		var l RequestLog
		var lines, pages sql.NullInt64
		if err := rows.Scan(&l.Seq, &l.ID, &l.KeyID, &l.KeyName, &l.At, &l.Method, &l.Path, &l.Status, &l.DurationMs,
			&l.ReqBytes, &l.RespBytes, &l.ContentType, &l.FileName, &l.IP, &l.UserAgent, &l.Error, &lines, &pages); err != nil {
			return nil, err
		}
		l.Lines, l.Pages = intPtr(lines), intPtr(pages)
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *Store) purgeRequestLogs(ctx context.Context) error {
	cutoff := s.now().Add(-requestLogTTL).UnixMilli()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM request_logs WHERE at_ms < ?`, cutoff); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM request_logs WHERE seq <= (SELECT MAX(seq) FROM request_logs) - ?`, requestLogMaxRows)
	return err
}

func nullInt(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func intPtr(n sql.NullInt64) *int {
	if !n.Valid {
		return nil
	}
	v := int(n.Int64)
	return &v
}

// captureRequest describes a finished data-plane request. It runs after the
// handler, so the multipart form (if any) is already parsed and cached.
func captureRequest(ctx *fasthttp.RequestCtx, id, userID, keyID string, started time.Time, elapsed time.Duration) RequestLog {
	l := RequestLog{
		ID:          id,
		userID:      userID,
		KeyID:       keyID,
		At:          started.UnixMilli(),
		Method:      string(ctx.Method()),
		Path:        string(ctx.Path()),
		Status:      ctx.Response.StatusCode(),
		DurationMs:  elapsed.Milliseconds(),
		ReqBytes:    int64(len(ctx.Request.Body())),
		RespBytes:   int64(len(ctx.Response.Body())),
		ContentType: truncate(mediaType(ctx.Request.Header.ContentType()), 100),
		IP:          clientIP(ctx),
		UserAgent:   truncate(string(ctx.Request.Header.UserAgent()), 300),
	}
	if bytes.HasPrefix(ctx.Request.Header.ContentType(), []byte("multipart/form-data")) && l.Status != 429 {
		if fh, err := ctx.FormFile("file"); err == nil {
			l.FileName = truncate(fh.Filename, 200)
			if ct := fh.Header.Get("Content-Type"); ct != "" {
				l.ContentType = truncate(ct, 100)
			}
		}
	}

	var body struct {
		Lines   []json.RawMessage `json:"lines"`
		Pages   []json.RawMessage `json:"pages"`
		Error   string            `json:"error"`
		Message string            `json:"message"`
		Detail  json.RawMessage   `json:"detail"`
	}
	if json.Unmarshal(ctx.Response.Body(), &body) == nil {
		if l.Status < 300 {
			if body.Lines != nil {
				n := len(body.Lines)
				l.Lines = &n
			}
			if body.Pages != nil {
				n := len(body.Pages)
				l.Pages = &n
			}
		} else {
			l.Error = errorSummary(body.Error, body.Message, body.Detail)
		}
	}
	return l
}

func errorSummary(code, message string, detail json.RawMessage) string {
	var parts []string
	if code != "" {
		parts = append(parts, code)
	}
	if message != "" {
		parts = append(parts, message)
	}
	if len(detail) > 0 {
		var s string
		if json.Unmarshal(detail, &s) == nil {
			parts = append(parts, s)
		} else {
			parts = append(parts, string(detail))
		}
	}
	return truncate(strings.Join(parts, ": "), 300)
}

func mediaType(ct []byte) string {
	s, _, _ := strings.Cut(string(ct), ";")
	return strings.TrimSpace(s)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "")
}
