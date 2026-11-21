package ocr

// Per-stage micro-benchmarks for the OCR request path. The goal is to attribute
// CPU cost to each stage that runs *around* ONNX inference (decode, preprocess,
// tensor packing, DB post-processing, CTC decode) so optimization targets are
// chosen from evidence, not vibes.
//
// Pure-Go stages need only OpenCV (gocv) and run anywhere the package compiles:
//   go test -run=^$ -bench=. -benchmem ./internal/ocr/
//   go test -run=^$ -bench=MatToDetInput -cpuprofile=det.prof ./internal/ocr/
//
// Model-gated stages (Detect/Recognize/DetectAndRecognize) need ONNX Runtime +
// models and self-skip otherwise. Point them at models with:
//   BENCH_MODELS_DIR=/app/models go test -run=^$ -bench=Inference ./internal/ocr/

import (
	"image"
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	"gocv.io/x/gocv"
)

// sinks defeat dead-code elimination so the compiler can't optimize the work away.
var (
	benchSinkF []float32
	benchSinkS string
	benchSinkQ []quad
)

func benchImagePath() string {
	if p := os.Getenv("BENCH_IMAGE"); p != "" {
		return p
	}
	return filepath.Join("..", "..", "testdata", "sim_layout_a.jpeg")
}

func loadBenchBytes(tb testing.TB) []byte {
	tb.Helper()
	data, err := os.ReadFile(benchImagePath())
	if err != nil {
		tb.Skipf("bench image unavailable (%s): %v", benchImagePath(), err)
	}
	return data
}

func loadBenchMat(tb testing.TB) gocv.Mat {
	tb.Helper()
	img, err := gocv.IMDecode(loadBenchBytes(tb), gocv.IMReadColor)
	if err != nil || img.Empty() {
		tb.Fatalf("decode failed: %v", err)
	}
	return img
}

// resizedMat returns a CV8UC3 Mat of the given size, representative of a det/rec
// model input (cost of tensor packing is governed by pixel count, not content).
func resizedMat(tb testing.TB, src gocv.Mat, w, h int) gocv.Mat {
	tb.Helper()
	out := gocv.NewMat()
	gocv.Resize(src, &out, image.Pt(w, h), 0, 0, gocv.InterpolationLinear)
	return out
}

// --- Stage 1: decode ---

func BenchmarkDecode(b *testing.B) {
	data := loadBenchBytes(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		img, err := gocv.IMDecode(data, gocv.IMReadColor)
		if err != nil {
			b.Fatal(err)
		}
		img.Close()
	}
}

// --- Stage 2: preprocessing ---

func BenchmarkBuildPreprocessContext(b *testing.B) {
	img := loadBenchMat(b)
	defer img.Close()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pctx := BuildPreprocessContext(img)
		pctx.Close()
	}
}

func BenchmarkFallbackVariants(b *testing.B) {
	img := loadBenchMat(b)
	defer img.Close()
	pctx := BuildPreprocessContext(img)
	defer pctx.Close()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		vs := FallbackVariants(pctx)
		for _, v := range vs {
			v.Image.Close()
		}
	}
}

// --- Stage 3: tensor packing (Mat -> normalized NCHW float32) ---

func BenchmarkMatToDetInput(b *testing.B) {
	img := loadBenchMat(b)
	defer img.Close()
	det := resizedMat(b, img, 960, 960) // representative det input
	defer det.Close()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchSinkF = matToDetInput(det)
	}
}

func BenchmarkMatToRecInput(b *testing.B) {
	img := loadBenchMat(b)
	defer img.Close()
	rec := resizedMat(b, img, 320, recHeight) // representative rec crop
	defer rec.Close()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchSinkF = matToRecInput(rec)
	}
}

// Slow variants exercise the original per-pixel GetVecbAt (cgo-per-pixel) path.
// Keeping them benchmarkable lets us quantify the cgo boundary cost — and how it
// differs across platforms (it is markedly worse on Linux/glibc than macOS).
func BenchmarkMatToDetInputSlow(b *testing.B) {
	img := loadBenchMat(b)
	defer img.Close()
	det := resizedMat(b, img, 960, 960)
	defer det.Close()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchSinkF = matToDetInputSlow(det)
	}
}

func BenchmarkMatToRecInputSlow(b *testing.B) {
	img := loadBenchMat(b)
	defer img.Close()
	rec := resizedMat(b, img, 320, recHeight)
	defer rec.Close()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchSinkF = matToRecInputSlow(rec)
	}
}

// --- Stage 4: DB detection post-processing (pure-Go pixel loops) ---

func BenchmarkDBBoxesFromBitmap(b *testing.B) {
	const w, h = 960, 960
	prob := make([]float32, w*h)
	// Seed ~12 rectangular "text" blobs so contour finding + boxScoreFast do work.
	rng := rand.New(rand.NewSource(1))
	for n := 0; n < 12; n++ {
		x0 := rng.Intn(w - 200)
		y0 := rng.Intn(h - 40)
		bw := 120 + rng.Intn(80)
		bh := 20 + rng.Intn(20)
		for y := y0; y < y0+bh && y < h; y++ {
			for x := x0; x < x0+bw && x < w; x++ {
				prob[y*w+x] = 0.9
			}
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchSinkQ = dbBoxesFromBitmap(prob, w, h, 0.3, 0.6, 1.5, 3, 1, 1, w, h)
	}
}

// --- Stage 5: CTC greedy decode ---

func BenchmarkCTCGreedyDecode(b *testing.B) {
	const seqLen, numClasses = 40, 438
	data := make([]float32, seqLen*numClasses)
	rng := rand.New(rand.NewSource(2))
	for i := range data {
		data[i] = rng.Float32()
	}
	dict := make([]string, numClasses-2)
	for i := range dict {
		dict[i] = string(rune('a' + (i % 26)))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s, _, _ := ctcGreedyDecode(data, seqLen, numClasses, dict, false)
		benchSinkS = s
	}
}

// --- Model-gated stages: real ONNX inference ---

func benchEngine(tb testing.TB) *Engine {
	tb.Helper()
	modelsDir := os.Getenv("BENCH_MODELS_DIR")
	if modelsDir == "" {
		modelsDir = filepath.Join("..", "..", "models")
	}
	if _, err := os.Stat(modelsDir); err != nil {
		tb.Skipf("models dir unavailable (%s); set BENCH_MODELS_DIR", modelsDir)
	}
	eng, err := newEngine(EngineConfig{
		ModelsDir:    modelsDir,
		ModelSet:     ModelSetAuto,
		IntraThreads: 1,
		InterThreads: 1,
	})
	if err != nil {
		tb.Skipf("engine init failed (need ONNX Runtime lib): %v", err)
	}
	return eng
}

func BenchmarkInferenceDetect(b *testing.B) {
	eng := benchEngine(b)
	defer eng.Close()
	img := loadBenchMat(b)
	defer img.Close()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := eng.detect(img); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkInferenceRecognize(b *testing.B) {
	eng := benchEngine(b)
	defer eng.Close()
	img := loadBenchMat(b)
	defer img.Close()
	crop := resizedMat(b, img, 320, recHeight)
	defer crop.Close()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := eng.recognize(crop); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkInferenceDetectAndRecognize(b *testing.B) {
	eng := benchEngine(b)
	defer eng.Close()
	img := loadBenchMat(b)
	defer img.Close()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		lines, err := eng.DetectAndRecognize(img)
		if err != nil {
			b.Fatal(err)
		}
		_ = lines
	}
}
