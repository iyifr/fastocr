package ocr

import (
	"context"
	"os"
	"slices"
	"testing"
)

// Needs real models: FASTOCR_TEST_MODELS=/path/to/models go test ./internal/ocr -run Spaces
func TestGeneralOCRKeepsSpacesButSIMPathDoesNot(t *testing.T) {
	dir := os.Getenv("FASTOCR_TEST_MODELS")
	if dir == "" {
		t.Skip("set FASTOCR_TEST_MODELS to a models directory")
	}
	img, err := os.ReadFile("../../web/public/sample-receipt.png")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := NewPool(EngineConfig{ModelsDir: dir, ModelSet: "auto", IntraThreads: 1, InterThreads: 1}, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	general := pool.ProcessLines(context.Background(), img).Lines
	for _, want := range []string{"CORNER BAKERY", "Thank you, come again!"} {
		if !slices.Contains(general, want) {
			t.Errorf("general OCR missing %q in %q", want, general)
		}
	}

	decoded, err := decodeImage(img)
	if err != nil {
		t.Fatal(err)
	}
	defer decoded.Close()
	sim, err := detectAndRecognize(context.Background(), pool, decoded, false)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(sim, "CORNERBAKERY") {
		t.Errorf("SIM path should still decode without spaces, got %q", sim)
	}
	// The space flag must not leak to the next borrower of the engine.
	again := pool.ProcessLines(context.Background(), img).Lines
	if !slices.Equal(again, general) {
		t.Errorf("general OCR changed after a SIM call: %q vs %q", again, general)
	}
}
