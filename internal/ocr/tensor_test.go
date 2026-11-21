package ocr

import (
	"testing"

	"gocv.io/x/gocv"
)

// fillPattern writes a deterministic byte pattern into a CV8UC3 Mat's buffer so
// the fast and slow tensor packers read identical pixels.
func fillPattern(t *testing.T, m gocv.Mat) {
	t.Helper()
	buf, err := m.DataPtrUint8()
	if err != nil {
		t.Fatalf("DataPtrUint8: %v", err)
	}
	for i := range buf {
		buf[i] = byte((i*37 + 11) % 256)
	}
}

func assertIdentical(t *testing.T, fast, slow []float32) {
	t.Helper()
	if len(fast) != len(slow) {
		t.Fatalf("length mismatch: fast=%d slow=%d", len(fast), len(slow))
	}
	for i := range fast {
		if fast[i] != slow[i] {
			t.Fatalf("value mismatch at %d: fast=%v slow=%v", i, fast[i], slow[i])
		}
	}
}

// Odd dimensions (not multiples of 8/32) guard against any row-stride
// assumption in the single-buffer read.
func TestMatToDetInputBitIdenticalToSlow(t *testing.T) {
	m := gocv.NewMatWithSize(123, 77, gocv.MatTypeCV8UC3)
	defer m.Close()
	fillPattern(t, m)
	assertIdentical(t, matToDetInput(m), matToDetInputSlow(m))
}

func TestMatToRecInputBitIdenticalToSlow(t *testing.T) {
	m := gocv.NewMatWithSize(recHeight, 321, gocv.MatTypeCV8UC3)
	defer m.Close()
	fillPattern(t, m)
	assertIdentical(t, matToRecInput(m), matToRecInputSlow(m))
}
