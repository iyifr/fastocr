package handler

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"strings"
	"time"

	"github.com/iyifr/fastocr/internal/convert"
	"github.com/iyifr/fastocr/internal/ocr"
	"github.com/valyala/fasthttp"
	"gocv.io/x/gocv"
)

const (
	// RequestTimeout is the hard deadline for a single image OCR request.
	RequestTimeout = 10 * time.Second
	// DocumentTimeout is the hard deadline for PDF/PPTX convert + OCR.
	DocumentTimeout = 60 * time.Second
	// MaxRequestBodySize is the fasthttp body cap (images and document uploads).
	MaxRequestBodySize = 50 * 1024 * 1024
	// DocDPI is the rasterization resolution for document OCR (default 150).
	// Lower DPI reduces per-crop recognition cost; 120 keeps text readable
	// for PaddleOCR while shrinking crop widths ~20%.
	DocDPI = 120
)

// Handler holds route handlers and OCR processors.
// sim is SIM/Mifi/general image OCR (unchanged budget).
// doc is document-only OCR for PDF/PPTX — never shared with SIM.
type Handler struct {
	ocr          ocr.Processor // SIM / Mifi / /ocr/general
	doc          ocr.Processor // /document/ocr only
	render       func(context.Context, []byte, string) ([][]byte, error)
	renderStream func(context.Context, []byte, string) (<-chan convert.PageImage, <-chan error)
	cache        *resultCache // general OCR results by user + image hash
}

// New creates a Handler. If doc is nil, document routes reuse the SIM processor
// (tests). Production always passes a dedicated document pool.
func New(sim ocr.Processor, doc ocr.Processor) *Handler {
	if doc == nil {
		doc = sim
	}
	return &Handler{
		ocr:    sim,
		doc:    doc,
		cache:  newResultCache(defaultCacheBytes, defaultCacheTTL),
		render: convert.Pages,
		renderStream: func(ctx context.Context, data []byte, filename string) (<-chan convert.PageImage, <-chan error) {
			return convert.PagesStreamDPI(ctx, data, filename, DocDPI)
		},
	}
}

// Route is the main fasthttp request handler / router.
func (h *Handler) Route(ctx *fasthttp.RequestCtx) {
	switch string(ctx.Path()) {
	case "/":
		h.healthCheck(ctx)
	case "/docs", "/swagger":
		h.serveSwaggerUI(ctx)
	case "/openapi.json":
		h.serveOpenAPI(ctx)
	case "/ocr":
		if ctx.IsPost() {
			h.extractText(ctx)
		} else {
			ctx.SetStatusCode(fasthttp.StatusMethodNotAllowed)
		}
	case "/ocr/upload":
		if ctx.IsPost() {
			h.extractTextUpload(ctx)
		} else {
			ctx.SetStatusCode(fasthttp.StatusMethodNotAllowed)
		}
	case "/ocr/quality":
		if ctx.IsPost() {
			h.checkQuality(ctx)
		} else {
			ctx.SetStatusCode(fasthttp.StatusMethodNotAllowed)
		}
	case "/ocr/general":
		if ctx.IsPost() {
			h.extractTextGeneral(ctx)
		} else {
			ctx.SetStatusCode(fasthttp.StatusMethodNotAllowed)
		}
	case "/ocr/general/upload":
		if ctx.IsPost() {
			h.extractTextGeneralUpload(ctx)
		} else {
			ctx.SetStatusCode(fasthttp.StatusMethodNotAllowed)
		}
	case "/document/ocr":
		if ctx.IsPost() {
			h.extractDocument(ctx)
		} else {
			ctx.SetStatusCode(fasthttp.StatusMethodNotAllowed)
		}
	default:
		ctx.SetStatusCode(fasthttp.StatusNotFound)
		writeJSON(ctx, map[string]string{"error": "not found"})
	}
}

// --- request/response types ---

type ocrRequest struct {
	Image string `json:"image"`
	Type  string `json:"type"`
}

type generalOCRRequest struct {
	Image string `json:"image"`
}

type healthResponse struct {
	Message string `json:"message"`
	Status  string `json:"status"`
}

type errorDetail struct {
	Detail interface{} `json:"detail"`
}

// --- handlers ---

func (h *Handler) healthCheck(ctx *fasthttp.RequestCtx) {
	writeJSON(ctx, healthResponse{
		Message: "fastocr API is running — interactive docs at /docs",
		Status:  "healthy",
	})
}

func (h *Handler) extractText(ctx *fasthttp.RequestCtx) {
	start := time.Now()

	var req ocrRequest
	if err := json.Unmarshal(ctx.PostBody(), &req); err != nil {
		ctx.SetStatusCode(fasthttp.StatusUnprocessableEntity)
		writeJSON(ctx, errorDetail{Detail: "invalid JSON: " + err.Error()})
		return
	}

	if req.Image == "" {
		ctx.SetStatusCode(fasthttp.StatusBadRequest)
		writeJSON(ctx, errorDetail{Detail: "Please provide a valid image"})
		return
	}
	if req.Type != "SIM" && req.Type != "Mifi" {
		ctx.SetStatusCode(fasthttp.StatusUnprocessableEntity)
		writeJSON(ctx, errorDetail{Detail: "type must be 'SIM' or 'Mifi'"})
		return
	}

	ocrCtx, cancel := context.WithTimeout(context.Background(), RequestTimeout)
	defer cancel()

	imageBytes, err := decodeBase64(req.Image)
	if err != nil {
		ctx.SetStatusCode(fasthttp.StatusBadRequest)
		writeJSON(ctx, errorDetail{Detail: "invalid base64 image"})
		return
	}

	imgHash := fmt.Sprintf("%x", md5.Sum(imageBytes))[:8]
	clientIP := ctx.RemoteAddr().String()
	log.Printf("[REQ %s] [%s] /ocr called | type=%s | size=%d bytes", imgHash, clientIP, req.Type, len(imageBytes))

	result := h.ocr.Process(ocrCtx, imageBytes, req.Type)

	elapsed := time.Since(start)
	if isRequestTimeout(ocrCtx.Err()) || ocrResultTimedOut(result.Error) {
		log.Printf("[REQ %s] /ocr timed out after %v", imgHash, elapsed)
		writeServerTimeout(ctx)
		return
	}
	log.Printf("[REQ %s] /ocr completed in %v | content_ok=%v", imgHash, elapsed, result.ContentOK)

	writeJSON(ctx, result)
}

// extractTextUpload handles multipart/form-data uploads so a raw image file can
// be sent directly (e.g. from Swagger UI's "Try it out") without base64 encoding.
// Form fields: "file" (the image) and "type" ("SIM" or "Mifi", defaults to SIM).
func (h *Handler) extractTextUpload(ctx *fasthttp.RequestCtx) {
	start := time.Now()

	reqType := string(ctx.FormValue("type"))
	if reqType == "" {
		reqType = "SIM"
	}
	if reqType != "SIM" && reqType != "Mifi" {
		ctx.SetStatusCode(fasthttp.StatusUnprocessableEntity)
		writeJSON(ctx, errorDetail{Detail: "type must be 'SIM' or 'Mifi'"})
		return
	}

	fileHeader, err := ctx.FormFile("file")
	if err != nil {
		ctx.SetStatusCode(fasthttp.StatusBadRequest)
		writeJSON(ctx, errorDetail{Detail: "please upload an image in the 'file' form field"})
		return
	}

	f, err := fileHeader.Open()
	if err != nil {
		ctx.SetStatusCode(fasthttp.StatusBadRequest)
		writeJSON(ctx, errorDetail{Detail: "could not open uploaded file"})
		return
	}
	defer f.Close()

	imageBytes, err := io.ReadAll(f)
	if err != nil || len(imageBytes) == 0 {
		ctx.SetStatusCode(fasthttp.StatusBadRequest)
		writeJSON(ctx, errorDetail{Detail: "uploaded file is empty or unreadable"})
		return
	}

	ocrCtx, cancel := context.WithTimeout(context.Background(), RequestTimeout)
	defer cancel()

	imgHash := fmt.Sprintf("%x", md5.Sum(imageBytes))[:8]
	clientIP := ctx.RemoteAddr().String()
	log.Printf("[REQ %s] [%s] /ocr/upload called | type=%s | file=%s | size=%d bytes", imgHash, clientIP, reqType, fileHeader.Filename, len(imageBytes))

	result := h.ocr.Process(ocrCtx, imageBytes, reqType)

	elapsed := time.Since(start)
	if isRequestTimeout(ocrCtx.Err()) || ocrResultTimedOut(result.Error) {
		log.Printf("[REQ %s] /ocr/upload timed out after %v", imgHash, elapsed)
		writeServerTimeout(ctx)
		return
	}
	log.Printf("[REQ %s] /ocr/upload completed in %v | content_ok=%v", imgHash, elapsed, result.ContentOK)

	writeJSON(ctx, result)
}

func (h *Handler) extractTextGeneral(ctx *fasthttp.RequestCtx) {
	var req generalOCRRequest
	if err := json.Unmarshal(ctx.PostBody(), &req); err != nil {
		ctx.SetStatusCode(fasthttp.StatusUnprocessableEntity)
		writeJSON(ctx, errorDetail{Detail: "invalid JSON: " + err.Error()})
		return
	}
	if req.Image == "" {
		ctx.SetStatusCode(fasthttp.StatusBadRequest)
		writeJSON(ctx, errorDetail{Detail: "Please provide a valid image"})
		return
	}
	imageBytes, err := decodeBase64(req.Image)
	if err != nil {
		ctx.SetStatusCode(fasthttp.StatusBadRequest)
		writeJSON(ctx, errorDetail{Detail: "invalid base64 image"})
		return
	}
	h.runGeneralOCR(ctx, imageBytes, "/ocr/general")
}

func (h *Handler) extractTextGeneralUpload(ctx *fasthttp.RequestCtx) {
	fileHeader, err := ctx.FormFile("file")
	if err != nil {
		ctx.SetStatusCode(fasthttp.StatusBadRequest)
		writeJSON(ctx, errorDetail{Detail: "please upload an image in the 'file' form field"})
		return
	}
	f, err := fileHeader.Open()
	if err != nil {
		ctx.SetStatusCode(fasthttp.StatusBadRequest)
		writeJSON(ctx, errorDetail{Detail: "could not open uploaded file"})
		return
	}
	defer f.Close()
	imageBytes, err := io.ReadAll(f)
	if err != nil || len(imageBytes) == 0 {
		ctx.SetStatusCode(fasthttp.StatusBadRequest)
		writeJSON(ctx, errorDetail{Detail: "uploaded file is empty or unreadable"})
		return
	}
	h.runGeneralOCR(ctx, imageBytes, "/ocr/general/upload")
}

func (h *Handler) extractDocument(ctx *fasthttp.RequestCtx) {
	fileHeader, err := ctx.FormFile("file")
	if err != nil {
		ctx.SetStatusCode(fasthttp.StatusBadRequest)
		writeJSON(ctx, errorDetail{Detail: "please upload a PDF or PPTX in the 'file' form field"})
		return
	}
	f, err := fileHeader.Open()
	if err != nil {
		ctx.SetStatusCode(fasthttp.StatusBadRequest)
		writeJSON(ctx, errorDetail{Detail: "could not open uploaded file"})
		return
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil || len(data) == 0 {
		ctx.SetStatusCode(fasthttp.StatusBadRequest)
		writeJSON(ctx, errorDetail{Detail: "uploaded file is empty or unreadable"})
		return
	}

	start := time.Now()
	docCtx, cancel := context.WithTimeout(context.Background(), DocumentTimeout)
	defer cancel()

	imgHash := fmt.Sprintf("%x", md5.Sum(data))[:8]
	log.Printf("[REQ %s] [%s] /document/ocr called | file=%s | size=%d bytes", imgHash, ctx.RemoteAddr().String(), fileHeader.Filename, len(data))

	// Stream convert→OCR on the document pool only (SIM pool untouched).
	pageCh, errc := h.renderStream(docCtx, data, fileHeader.Filename)
	result := ocr.OCRPageStream(docCtx, h.doc, pageCh)
	if err := <-errc; err != nil && len(result.Pages) == 0 {
		if isRequestTimeout(docCtx.Err()) {
			log.Printf("[REQ %s] /document/ocr timed out after %v", imgHash, time.Since(start))
			writeServerTimeout(ctx)
			return
		}
		ctx.SetStatusCode(fasthttp.StatusBadRequest)
		writeJSON(ctx, errorDetail{Detail: err.Error()})
		return
	}
	elapsed := time.Since(start)
	if isRequestTimeout(docCtx.Err()) || ocrResultTimedOut(result.Error) {
		log.Printf("[REQ %s] /document/ocr timed out after %v", imgHash, elapsed)
		writeServerTimeout(ctx)
		return
	}
	log.Printf("[REQ %s] /document/ocr completed in %v | content_ok=%v pages=%d", imgHash, elapsed, result.ContentOK, len(result.Pages))
	writeJSON(ctx, result)
}

func (h *Handler) runGeneralOCR(ctx *fasthttp.RequestCtx, imageBytes []byte, route string) {
	start := time.Now()
	// The hash has to come before OCR: it is the only way to know the result
	// is already cached. SHA-256 runs at GB/s, so even a 6 MB photo costs ~3 ms.
	scope, _ := ctx.UserValue("user_id").(string)
	key := keyFor(scope, imageBytes)
	hashDur := time.Since(start)
	imgHash := fmt.Sprintf("%x", key[:4])

	if result, ok := h.cache.get(key); ok {
		ctx.Response.Header.Set("X-Cache", "HIT")
		ctx.Response.Header.Set("Server-Timing", fmt.Sprintf("hash;dur=%.1f, ocr;desc=cached;dur=0", msf(hashDur)))
		log.Printf("[REQ %s] %s cache hit in %v | lines=%d", imgHash, route, time.Since(start), len(result.Lines))
		writeJSON(ctx, result)
		return
	}

	log.Printf("[REQ %s] [%s] %s called | size=%d bytes", imgHash, ctx.RemoteAddr().String(), route, len(imageBytes))
	ocrCtx, cancel := context.WithTimeout(context.Background(), RequestTimeout)
	defer cancel()
	ocrStart := time.Now()
	result := h.ocr.ProcessLines(ocrCtx, imageBytes)
	ocrDur := time.Since(ocrStart)
	if isRequestTimeout(ocrCtx.Err()) || ocrResultTimedOut(result.Error) {
		log.Printf("[REQ %s] %s timed out after %v", imgHash, route, time.Since(start))
		writeServerTimeout(ctx)
		return
	}
	log.Printf("[REQ %s] %s completed in %v | content_ok=%v lines=%d", imgHash, route, time.Since(start), result.ContentOK, len(result.Lines))
	ctx.Response.Header.Set("X-Cache", "MISS")
	ctx.Response.Header.Set("Server-Timing", fmt.Sprintf("hash;dur=%.1f, ocr;dur=%.1f", msf(hashDur), msf(ocrDur)))
	writeJSON(ctx, result)
	if result.Error == "" {
		go h.cache.put(key, result) // stored off the request path
	}
}

func msf(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func (h *Handler) checkQuality(ctx *fasthttp.RequestCtx) {
	var req ocrRequest
	if err := json.Unmarshal(ctx.PostBody(), &req); err != nil {
		ctx.SetStatusCode(fasthttp.StatusUnprocessableEntity)
		writeJSON(ctx, errorDetail{Detail: "invalid JSON"})
		return
	}

	imageBytes, err := decodeBase64(req.Image)
	if err != nil {
		ctx.SetStatusCode(fasthttp.StatusBadRequest)
		writeJSON(ctx, errorDetail{Detail: "invalid base64 image"})
		return
	}

	img, decErr := gocv.IMDecode(imageBytes, gocv.IMReadColor)
	if decErr != nil || img.Empty() {
		ctx.SetStatusCode(fasthttp.StatusBadRequest)
		writeJSON(ctx, errorDetail{Detail: "failed to decode image"})
		return
	}
	defer img.Close()

	quality := ocr.AssessQuality(img)

	if ocr.IsLowResolution(quality) {
		ctx.SetStatusCode(fasthttp.StatusBadRequest)
		writeJSON(ctx, map[string]interface{}{
			"message":       "Image resolution is too low for reliable OCR",
			"issues":        quality.Issues,
			"quality_score": quality.QualityScore,
			"image_size":    quality.ImageSize,
		})
		return
	}

	writeJSON(ctx, quality)
}

// --- helpers ---

func writeServerTimeout(ctx *fasthttp.RequestCtx) {
	ctx.SetStatusCode(fasthttp.StatusGatewayTimeout)
	writeJSON(ctx, errorDetail{Detail: "server timeout"})
}

func isRequestTimeout(err error) bool {
	return errors.Is(err, context.DeadlineExceeded)
}

func ocrResultTimedOut(errMsg string) bool {
	if errMsg == "" {
		return false
	}
	return strings.Contains(errMsg, "context deadline exceeded")
}

func writeJSON(ctx *fasthttp.RequestCtx, v interface{}) {
	ctx.SetContentType("application/json")
	data, err := json.Marshal(v)
	if err != nil {
		ctx.SetStatusCode(fasthttp.StatusInternalServerError)
		ctx.WriteString(`{"error":"json marshal failed"}`)
		return
	}
	ctx.Write(data)
}

func decodeBase64(s string) ([]byte, error) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		b, err = base64.RawStdEncoding.DecodeString(s)
	}
	return b, err
}
