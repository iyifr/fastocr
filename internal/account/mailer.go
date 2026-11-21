package account

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"
)

// Mailer delivers sign-in codes.
type Mailer interface {
	SendCode(ctx context.Context, email, code string) error
}

const plunkSendURL = "https://next-api.useplunk.com/v1/send"

// PlunkMailer sends transactional email through Plunk's send API.
type PlunkMailer struct {
	APIKey string
	From   string // optional; Plunk uses the project default sender when empty
	Client *http.Client
	URL    string
}

func NewPlunkMailer(apiKey, from string) *PlunkMailer {
	return &PlunkMailer{APIKey: apiKey, From: from, Client: &http.Client{Timeout: 10 * time.Second}, URL: plunkSendURL}
}

func (m *PlunkMailer) SendCode(ctx context.Context, email, code string) error {
	payload := map[string]string{
		"to":      email,
		"subject": fmt.Sprintf("%s is your fastocr sign-in code", code),
		"body":    codeEmailHTML(code),
	}
	if m.From != "" {
		payload["from"] = m.From
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+m.APIKey)
	req.Header.Set("Content-Type", "application/json")
	res, err := m.Client.Do(req)
	if err != nil {
		return fmt.Errorf("plunk send: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		detail, _ := io.ReadAll(io.LimitReader(res.Body, 2048))
		return fmt.Errorf("plunk send: status %d: %s", res.StatusCode, detail)
	}
	return nil
}

func codeEmailHTML(code string) string {
	return `<div style="font-family:-apple-system,Segoe UI,Helvetica,Arial,sans-serif;max-width:420px;margin:0 auto;padding:24px">
<p style="font-size:15px;color:#111">Your fastocr sign-in code:</p>
<p style="font-size:32px;font-weight:700;letter-spacing:6px;margin:16px 0;color:#111">` + code + `</p>
<p style="font-size:13px;color:#555">It expires in 10 minutes. If you didn't request it, ignore this email.</p>
</div>`
}

// LogMailer prints codes to the server log. Local development only.
type LogMailer struct{}

func (LogMailer) SendCode(_ context.Context, email, code string) error {
	log.Printf("[auth] DEV sign-in code for %s: %s", email, code)
	return nil
}
