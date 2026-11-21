package ocr

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestProcessLines_BadImage(t *testing.T) {
	got := processLines(context.Background(), nil, []byte("not an image"))
	if got.ContentOK {
		t.Fatal("content_ok = true, want false")
	}
	if got.Error == "" {
		t.Fatal("expected decode error")
	}
	if got.Lines == nil {
		t.Fatal("lines must be empty slice, not nil")
	}
}

func TestProcessLines_CanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got := processLines(ctx, nil, []byte("ignored"))
	if got.ContentOK || got.Error == "" {
		t.Fatalf("got content_ok=%v error=%q, want canceled", got.ContentOK, got.Error)
	}
}

func TestProcessLines_SIMImage(t *testing.T) {
	eng := benchEngine(t)
	defer eng.Close()
	proc := NewProcessor(eng)

	imgPath := filepath.Join("..", "..", "testdata", "sim_layout_a.jpeg")
	imgBytes, err := os.ReadFile(imgPath)
	if err != nil {
		t.Skipf("testdata missing (%s): %v", imgPath, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	got := proc.ProcessLines(ctx, imgBytes)
	if got.Error != "" {
		t.Fatalf("error=%q", got.Error)
	}
	if !got.ContentOK || len(got.Lines) == 0 {
		t.Fatalf("content_ok=%v lines=%d, want at least one line", got.ContentOK, len(got.Lines))
	}
	t.Logf("lines (%d): %q", len(got.Lines), got.Lines)
}
