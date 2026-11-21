package ocr

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveModelPathsAutoPrefersPPOCRv5(t *testing.T) {
	dir := t.TempDir()
	ppv5 := filepath.Join(dir, "ppocrv5")
	if err := os.MkdirAll(ppv5, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"det.onnx", "rec.onnx", "dict.txt"} {
		if err := os.WriteFile(filepath.Join(ppv5, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	got, err := resolveModelPaths(EngineConfig{ModelsDir: dir, ModelSet: ModelSetAuto})
	if err != nil {
		t.Fatalf("resolveModelPaths: %v", err)
	}
	if got.Set != ModelSetPPOCRv5 {
		t.Fatalf("set = %q, want %q", got.Set, ModelSetPPOCRv5)
	}
	if filepath.Base(got.DetPath) != "det.onnx" {
		t.Fatalf("det = %q", got.DetPath)
	}
}

func TestResolveModelPathsExplicitPPOCRv4(t *testing.T) {
	dir := t.TempDir()
	ppv4 := filepath.Join(dir, "ppocrv4")
	if err := os.MkdirAll(ppv4, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"det.onnx", "rec.onnx", "en_dict.txt"} {
		if err := os.WriteFile(filepath.Join(ppv4, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	got, err := resolveModelPaths(EngineConfig{ModelsDir: dir, ModelSet: ModelSetPPOCRv4})
	if err != nil {
		t.Fatalf("resolveModelPaths: %v", err)
	}
	if got.Set != ModelSetPPOCRv4 {
		t.Fatalf("set = %q, want %q", got.Set, ModelSetPPOCRv4)
	}
}
