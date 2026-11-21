package ocr

import (
	"context"
)

// Processor runs the full OCR pipeline. Implemented by Pool and engineProcessor.
type Processor interface {
	Process(ctx context.Context, imgBytes []byte, requestType string) OCRResult
	// ProcessLines runs detection+recognition only: no SIM straighten, no
	// strategy fan-out, no SIM/Mifi field parsing.
	ProcessLines(ctx context.Context, imgBytes []byte) LinesResult
	Close() error
}

// LinesResult is the general OCR output: raw text lines in reading order.
type LinesResult struct {
	Lines     []string `json:"lines"`
	ContentOK bool     `json:"content_ok"`
	Error     string   `json:"error,omitempty"`
}

// engineProcessor adapts a single Engine to Processor. The engine is held in a
// one-slot lease so inference is serialized — a single ONNX session must not be
// driven by concurrent fan-out goroutines beyond what it can safely handle.
type engineProcessor struct {
	engine *Engine
	slot   chan *Engine
}

var _ Processor = (*engineProcessor)(nil)
var _ engineLease = (*engineProcessor)(nil)

// NewProcessor wraps one Engine as a Processor (single-engine, serialized).
func NewProcessor(engine *Engine) Processor {
	p := &engineProcessor{engine: engine, slot: make(chan *Engine, 1)}
	p.slot <- engine
	return p
}

func (p *engineProcessor) acquireEngine(ctx context.Context) (*Engine, error) {
	select {
	case eng := <-p.slot:
		return eng, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (p *engineProcessor) releaseEngine(eng *Engine) {
	p.slot <- eng
}

func (p *engineProcessor) Process(ctx context.Context, imgBytes []byte, requestType string) OCRResult {
	return processImage(ctx, p, imgBytes, requestType)
}

func (p *engineProcessor) ProcessLines(ctx context.Context, imgBytes []byte) LinesResult {
	return processLines(ctx, p, imgBytes)
}

func (p *engineProcessor) Close() error {
	return p.engine.Close()
}
