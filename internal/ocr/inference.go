package ocr

import (
	"context"
	"fmt"

	"gocv.io/x/gocv"
)

// engineLease hands out an isolated engine for the duration of a single
// inference (one DetectAndRecognize call).
type engineLease interface {
	// acquireEngine blocks until an engine is free or ctx is done.
	acquireEngine(ctx context.Context) (*Engine, error)
	// releaseEngine returns an engine to the budget. Never call with nil.
	releaseEngine(*Engine)
}

// MaxInputMegapixels caps the image size.
var MaxInputMegapixels = 24.0

// decodeImage decodes JPEG/PNG bytes into a BGR Mat and enforces the input cap.
// On error it frees any partial Mat and returns a zero Mat the caller must not
// close.
func decodeImage(imgBytes []byte) (gocv.Mat, error) {
	img, err := gocv.IMDecode(imgBytes, gocv.IMReadColor)
	if err != nil || img.Empty() {
		img.Close()
		return gocv.Mat{}, fmt.Errorf("failed to decode image: %v", err)
	}
	if MaxInputMegapixels > 0 {
		mp := float64(img.Rows()*img.Cols()) / 1e6
		if mp > MaxInputMegapixels {
			img.Close()
			return gocv.Mat{}, fmt.Errorf("image too large: %.1f MP exceeds %.1f MP cap", mp, MaxInputMegapixels)
		}
	}
	return img, nil
}

// processImage decodes imgBytes and runs the OCR pipeline against a lease.
func processImage(ctx context.Context, lease engineLease, imgBytes []byte, requestType string) OCRResult {
	img, err := decodeImage(imgBytes)
	if err != nil {
		return OCRResult{Error: err.Error()}
	}
	defer img.Close()
	return processDecoded(ctx, lease, img, requestType)
}

// processLines decodes imgBytes and runs a single detect+recognize pass.
// Native resolution is kept (decodeImage already caps megapixels); the detector
// resizes internally. SIM preprocess/strategies are skipped.
func processLines(ctx context.Context, lease engineLease, imgBytes []byte) LinesResult {
	if err := ctx.Err(); err != nil {
		return LinesResult{Lines: []string{}, Error: err.Error()}
	}
	img, err := decodeImage(imgBytes)
	if err != nil {
		return LinesResult{Lines: []string{}, Error: err.Error()}
	}
	defer img.Close()
	lines, err := detectAndRecognize(ctx, lease, img, true)
	if err != nil {
		return LinesResult{Lines: []string{}, Error: err.Error()}
	}
	if lines == nil {
		lines = []string{}
	}
	return LinesResult{Lines: lines, ContentOK: len(lines) > 0}
}

// detectAndRecognize borrows one engine, runs a single detection+recognition
// pass, and returns the engine to the budget.
//
// keepSpaces decodes the recognizer's space class. General OCR wants it; the
// SIM/Mifi strategies leave it off because their digit parsing expects
// unspaced runs. The engine is held exclusively, so setting it is race-free.
func detectAndRecognize(ctx context.Context, lease engineLease, img gocv.Mat, keepSpaces bool) ([]string, error) {
	eng, err := lease.acquireEngine(ctx)
	if err != nil {
		return nil, err
	}
	defer lease.releaseEngine(eng)
	eng.keepSpaces = keepSpaces
	defer func() { eng.keepSpaces = false }()
	return eng.DetectAndRecognize(img)
}
