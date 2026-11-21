package ocr

import (
	"context"
	"testing"

	"github.com/iyifr/fastocr/internal/convert"
)

type stubProc struct{}

func (stubProc) Process(context.Context, []byte, string) OCRResult { return OCRResult{} }
func (stubProc) Close() error                                      { return nil }
func (stubProc) ProcessLines(_ context.Context, img []byte) LinesResult {
	return LinesResult{Lines: []string{string(img)}, ContentOK: true}
}

func TestOCRPages_OrderAndOK(t *testing.T) {
	got := OCRPages(context.Background(), stubProc{}, [][]byte{[]byte("a"), []byte("b"), []byte("c")})
	if !got.ContentOK || len(got.Pages) != 3 {
		t.Fatalf("got %+v", got)
	}
	for i, want := range []string{"a", "b", "c"} {
		if got.Pages[i].Page != i+1 || len(got.Pages[i].Lines) != 1 || got.Pages[i].Lines[0] != want {
			t.Fatalf("page %d: %+v", i+1, got.Pages[i])
		}
	}
}

func TestOCRPageStream_Order(t *testing.T) {
	ch := make(chan convert.PageImage, 3)
	ch <- convert.PageImage{Page: 2, PNG: []byte("b")}
	ch <- convert.PageImage{Page: 1, PNG: []byte("a")}
	ch <- convert.PageImage{Page: 3, PNG: []byte("c")}
	close(ch)
	got := OCRPageStream(context.Background(), stubProc{}, ch)
	if !got.ContentOK || len(got.Pages) != 3 {
		t.Fatalf("got %+v", got)
	}
	for i, want := range []string{"a", "b", "c"} {
		if got.Pages[i].Page != i+1 || got.Pages[i].Lines[0] != want {
			t.Fatalf("page %d: %+v", i+1, got.Pages[i])
		}
	}
}

func TestOCRPages_Empty(t *testing.T) {
	got := OCRPages(context.Background(), stubProc{}, nil)
	if got.ContentOK || got.Error == "" {
		t.Fatalf("got %+v", got)
	}
}
