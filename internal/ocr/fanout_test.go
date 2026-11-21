package ocr

import (
	"bytes"
	"context"
	"log"
	"os"
	"strings"
	"testing"
	"time"
)

// TestFanoutCheck runs the real SIM pipeline on a given image and reports
// whether the fast path wins or the request fans out to fallback strategies.
// Diagnostic only — self-skips unless FANOUT_IMAGE (and models) are present:
//
//	FANOUT_IMAGE=testdata/image1.jpeg go test -run TestFanoutCheck -v ./internal/ocr/
func TestFanoutCheck(t *testing.T) {
	imgPath := os.Getenv("FANOUT_IMAGE")
	if imgPath == "" {
		t.Skip("set FANOUT_IMAGE to a jpeg path to check fan-out behavior")
	}
	imgBytes, err := os.ReadFile(imgPath)
	if err != nil {
		t.Fatalf("read %s: %v", imgPath, err)
	}
	reqType := os.Getenv("FANOUT_TYPE")
	if reqType == "" {
		reqType = "SIM"
	}

	eng := benchEngine(t) // resolves BENCH_MODELS_DIR / ../../models, skips if absent
	defer eng.Close()
	proc := NewProcessor(eng)

	// Capture the pipeline's logs so we can see which strategy branch was taken.
	var buf bytes.Buffer
	prevOut, prevFlags := log.Writer(), log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	start := time.Now()
	result := proc.Process(ctx, imgBytes, reqType)
	elapsed := time.Since(start)

	log.SetOutput(prevOut)
	log.SetFlags(prevFlags)

	logs := buf.String()
	fannedOut := strings.Contains(logs, "fan-out")
	fastPath := strings.Contains(logs, "skipping fallbacks") ||
		strings.Contains(logs, "complete result from primary")

	t.Logf("image=%s type=%s elapsed=%s", imgPath, reqType, elapsed.Round(time.Millisecond))
	t.Logf("result: content_ok=%v error=%q", result.ContentOK, result.Error)
	switch {
	case fastPath && !fannedOut:
		t.Logf("VERDICT: FAST PATH — primary strategy accepted, no fan-out")
	case fannedOut:
		t.Logf("VERDICT: FAN-OUT — primary strategy rejected, fell back to multiple strategies")
	default:
		t.Logf("VERDICT: UNCLEAR — inspect the strategy trace below")
	}

	t.Log("---- strategy trace ----")
	for _, line := range strings.Split(strings.TrimRight(logs, "\n"), "\n") {
		if line == "" {
			continue
		}
		if strings.Contains(line, "strategy") || strings.Contains(line, "fan-out") ||
			strings.Contains(line, "fallback") || strings.Contains(line, "skipping") {
			t.Logf("  %s", line)
		}
	}
}
