package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net"
	"testing"

	"github.com/iyifr/fastocr/internal/convert"
	"github.com/iyifr/fastocr/internal/ocr"
	"github.com/valyala/fasthttp"
	"github.com/valyala/fasthttp/fasthttputil"
)

type fakeProcessor struct {
	name     string
	lines    ocr.LinesResult
	processN int
	linesN   int
	lastType string
}

func (f *fakeProcessor) Process(_ context.Context, _ []byte, requestType string) ocr.OCRResult {
	f.processN++
	f.lastType = requestType
	return ocr.OCRResult{ContentOK: true, SIMSerial: strPtr(f.name)}
}

func (f *fakeProcessor) ProcessLines(context.Context, []byte) ocr.LinesResult {
	f.linesN++
	return f.lines
}

func strPtr(s string) *string { return &s }

func (f *fakeProcessor) Close() error { return nil }

func doJSON(t *testing.T, h *Handler, method, path, body string) (int, []byte) {
	t.Helper()
	ln := fasthttputil.NewInmemoryListener()
	server := &fasthttp.Server{Handler: h.Route}
	go func() { _ = server.Serve(ln) }()
	t.Cleanup(func() {
		_ = server.Shutdown()
		_ = ln.Close()
	})

	req := fasthttp.AcquireRequest()
	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseRequest(req)
	defer fasthttp.ReleaseResponse(resp)
	req.Header.SetMethod(method)
	req.SetRequestURI("http://ocr" + path)
	if body != "" {
		req.Header.SetContentType("application/json")
		req.SetBodyString(body)
	}

	client := &fasthttp.Client{
		Dial: func(string) (net.Conn, error) { return ln.Dial() },
	}
	if err := client.Do(req, resp); err != nil {
		t.Fatalf("request: %v", err)
	}
	return resp.StatusCode(), append([]byte(nil), resp.Body()...)
}

func TestOpenAPISpecJSON(t *testing.T) {
	var spec map[string]interface{}
	if err := json.Unmarshal([]byte(openAPISpec), &spec); err != nil {
		t.Fatalf("openapi.json is not valid JSON: %v", err)
	}
	paths, _ := spec["paths"].(map[string]interface{})
	for _, p := range []string{"/ocr/general", "/ocr/general/upload", "/document/ocr"} {
		if _, ok := paths[p]; !ok {
			t.Errorf("missing path %s", p)
		}
	}
}

func TestGeneralOCR_InvalidJSON(t *testing.T) {
	h := New(&fakeProcessor{}, nil)
	status, body := doJSON(t, h, "POST", "/ocr/general", `{`)
	if status != fasthttp.StatusUnprocessableEntity {
		t.Fatalf("status=%d body=%s", status, body)
	}
}

func TestGeneralOCR_EmptyImage(t *testing.T) {
	h := New(&fakeProcessor{}, nil)
	status, body := doJSON(t, h, "POST", "/ocr/general", `{"image":""}`)
	if status != fasthttp.StatusBadRequest {
		t.Fatalf("status=%d body=%s", status, body)
	}
}

func TestGeneralOCR_ReturnsLines(t *testing.T) {
	h := New(&fakeProcessor{lines: ocr.LinesResult{
		Lines:     []string{"MTN", "PUK 32884350"},
		ContentOK: true,
	}}, nil)
	payload := `{"image":"` + base64.StdEncoding.EncodeToString([]byte("fake-jpeg")) + `"}`
	status, body := doJSON(t, h, "POST", "/ocr/general", payload)
	if status != 200 {
		t.Fatalf("status=%d body=%s", status, body)
	}
	var got ocr.LinesResult
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("json: %v", err)
	}
	if !got.ContentOK || len(got.Lines) != 2 {
		t.Fatalf("got %+v", got)
	}
}

func TestGeneralOCR_MethodNotAllowed(t *testing.T) {
	h := New(&fakeProcessor{}, nil)
	status, _ := doJSON(t, h, "GET", "/ocr/general", "")
	if status != fasthttp.StatusMethodNotAllowed {
		t.Fatalf("status=%d", status)
	}
}

func TestGeneralOCRUpload_MissingFile(t *testing.T) {
	h := New(&fakeProcessor{}, nil)
	ln := fasthttputil.NewInmemoryListener()
	server := &fasthttp.Server{Handler: h.Route}
	go func() { _ = server.Serve(ln) }()
	t.Cleanup(func() {
		_ = server.Shutdown()
		_ = ln.Close()
	})

	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	_ = w.Close()

	req := fasthttp.AcquireRequest()
	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseRequest(req)
	defer fasthttp.ReleaseResponse(resp)
	req.Header.SetMethod("POST")
	req.SetRequestURI("http://ocr/ocr/general/upload")
	req.Header.SetContentType(w.FormDataContentType())
	req.SetBody(buf.Bytes())

	client := &fasthttp.Client{
		Dial: func(string) (net.Conn, error) { return ln.Dial() },
	}
	if err := client.Do(req, resp); err != nil {
		t.Fatalf("request: %v", err)
	}
	if resp.StatusCode() != fasthttp.StatusBadRequest {
		t.Fatalf("status=%d body=%s", resp.StatusCode(), resp.Body())
	}
}

func TestGeneralOCRUpload_ReturnsLines(t *testing.T) {
	h := New(&fakeProcessor{lines: ocr.LinesResult{
		Lines:     []string{"hello"},
		ContentOK: true,
	}}, nil)
	ln := fasthttputil.NewInmemoryListener()
	server := &fasthttp.Server{Handler: h.Route}
	go func() { _ = server.Serve(ln) }()
	t.Cleanup(func() {
		_ = server.Shutdown()
		_ = ln.Close()
	})

	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	fw, err := w.CreateFormFile("file", "page.jpeg")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write([]byte("fake-jpeg")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	req := fasthttp.AcquireRequest()
	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseRequest(req)
	defer fasthttp.ReleaseResponse(resp)
	req.Header.SetMethod("POST")
	req.SetRequestURI("http://ocr/ocr/general/upload")
	req.Header.SetContentType(w.FormDataContentType())
	req.SetBody(buf.Bytes())

	client := &fasthttp.Client{
		Dial: func(string) (net.Conn, error) { return ln.Dial() },
	}
	if err := client.Do(req, resp); err != nil {
		t.Fatalf("request: %v", err)
	}
	if resp.StatusCode() != 200 {
		t.Fatalf("status=%d body=%s", resp.StatusCode(), resp.Body())
	}
	var got ocr.LinesResult
	if err := json.Unmarshal(resp.Body(), &got); err != nil {
		t.Fatalf("json: %v", err)
	}
	if !got.ContentOK || len(got.Lines) != 1 || got.Lines[0] != "hello" {
		t.Fatalf("got %+v", got)
	}
}

func postMultipart(t *testing.T, h *Handler, path, filename string, file []byte) (int, []byte) {
	t.Helper()
	ln := fasthttputil.NewInmemoryListener()
	server := &fasthttp.Server{Handler: h.Route, MaxRequestBodySize: MaxRequestBodySize}
	go func() { _ = server.Serve(ln) }()
	t.Cleanup(func() {
		_ = server.Shutdown()
		_ = ln.Close()
	})

	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	if filename != "" {
		fw, err := w.CreateFormFile("file", filename)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(file); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	req := fasthttp.AcquireRequest()
	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseRequest(req)
	defer fasthttp.ReleaseResponse(resp)
	req.Header.SetMethod("POST")
	req.SetRequestURI("http://ocr" + path)
	req.Header.SetContentType(w.FormDataContentType())
	req.SetBody(buf.Bytes())

	client := &fasthttp.Client{
		Dial: func(string) (net.Conn, error) { return ln.Dial() },
	}
	if err := client.Do(req, resp); err != nil {
		t.Fatalf("request: %v", err)
	}
	return resp.StatusCode(), append([]byte(nil), resp.Body()...)
}

func TestSIMOCR_UsesSimProcessorNotDoc(t *testing.T) {
	sim := &fakeProcessor{name: "sim-pool"}
	doc := &fakeProcessor{name: "doc-pool", lines: ocr.LinesResult{Lines: []string{"doc"}, ContentOK: true}}
	h := New(sim, doc)

	payload := `{"image":"` + base64.StdEncoding.EncodeToString([]byte("fake-jpeg")) + `","type":"SIM"}`
	status, body := doJSON(t, h, "POST", "/ocr", payload)
	if status != 200 {
		t.Fatalf("status=%d body=%s", status, body)
	}
	var got ocr.OCRResult
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("json: %v", err)
	}
	if got.SIMSerial == nil || *got.SIMSerial != "sim-pool" {
		t.Fatalf("SIM /ocr used wrong processor: %+v", got)
	}
	if sim.processN != 1 || sim.lastType != "SIM" {
		t.Fatalf("sim Process calls=%d type=%q", sim.processN, sim.lastType)
	}
	if doc.processN != 0 || doc.linesN != 0 {
		t.Fatalf("document pool was touched: process=%d lines=%d", doc.processN, doc.linesN)
	}

	h.renderStream = func(context.Context, []byte, string) (<-chan convert.PageImage, <-chan error) {
		ch := make(chan convert.PageImage, 1)
		errc := make(chan error, 1)
		ch <- convert.PageImage{Page: 1, PNG: []byte("p1")}
		close(ch)
		errc <- nil
		close(errc)
		return ch, errc
	}
	status, _ = postMultipart(t, h, "/document/ocr", "in.pdf", []byte("%PDF"))
	if status != 200 {
		t.Fatalf("document status=%d", status)
	}
	if sim.processN != 1 || sim.linesN != 0 {
		t.Fatalf("SIM pool mutated by /document/ocr: process=%d lines=%d", sim.processN, sim.linesN)
	}
	if doc.linesN != 1 {
		t.Fatalf("doc ProcessLines calls=%d, want 1", doc.linesN)
	}
}

func TestDocumentOCR_MissingFile(t *testing.T) {
	h := New(&fakeProcessor{}, nil)
	status, body := postMultipart(t, h, "/document/ocr", "", nil)
	if status != fasthttp.StatusBadRequest {
		t.Fatalf("status=%d body=%s", status, body)
	}
}

func TestDocumentOCR_ConvertError(t *testing.T) {
	h := New(&fakeProcessor{}, nil)
	h.renderStream = func(context.Context, []byte, string) (<-chan convert.PageImage, <-chan error) {
		ch := make(chan convert.PageImage)
		errc := make(chan error, 1)
		close(ch)
		errc <- errors.New("unsupported file type: need PDF or PPTX")
		close(errc)
		return ch, errc
	}
	status, body := postMultipart(t, h, "/document/ocr", "notes.txt", []byte("hello"))
	if status != fasthttp.StatusBadRequest {
		t.Fatalf("status=%d body=%s", status, body)
	}
}

func TestDocumentOCR_Pages(t *testing.T) {
	h := New(&fakeProcessor{lines: ocr.LinesResult{Lines: []string{"hello"}, ContentOK: true}}, nil)
	h.renderStream = func(context.Context, []byte, string) (<-chan convert.PageImage, <-chan error) {
		ch := make(chan convert.PageImage, 2)
		errc := make(chan error, 1)
		ch <- convert.PageImage{Page: 1, PNG: []byte("p1")}
		ch <- convert.PageImage{Page: 2, PNG: []byte("p2")}
		close(ch)
		errc <- nil
		close(errc)
		return ch, errc
	}
	status, body := postMultipart(t, h, "/document/ocr", "deck.pptx", []byte("fake"))
	if status != 200 {
		t.Fatalf("status=%d body=%s", status, body)
	}
	var got ocr.DocumentResult
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("json: %v", err)
	}
	if !got.ContentOK || len(got.Pages) != 2 {
		t.Fatalf("got %+v", got)
	}
	if got.Pages[0].Page != 1 || got.Pages[1].Page != 2 {
		t.Fatalf("page numbers: %+v", got.Pages)
	}
}
