package ocr

import (
	"context"
	"sort"
	"sync"

	"github.com/iyifr/fastocr/internal/convert"
)

// PageLines is one rasterized document page after OCR.
type PageLines struct {
	Page  int      `json:"page"`
	Lines []string `json:"lines"`
}

// DocumentResult is OCR output for a multi-page PDF or PPTX.
type DocumentResult struct {
	Pages     []PageLines `json:"pages"`
	ContentOK bool        `json:"content_ok"`
	Error     string      `json:"error,omitempty"`
}

// OCRPages runs ProcessLines on each PNG in parallel against the document pool.
func OCRPages(ctx context.Context, proc Processor, pngs [][]byte) DocumentResult {
	if len(pngs) == 0 {
		return DocumentResult{Pages: []PageLines{}, Error: "no pages to OCR"}
	}
	pages := make([]PageLines, len(pngs))
	var wg sync.WaitGroup
	for i, png := range pngs {
		wg.Add(1)
		go func(i int, png []byte) {
			defer wg.Done()
			got := proc.ProcessLines(ctx, png)
			lines := got.Lines
			if lines == nil {
				lines = []string{}
			}
			pages[i] = PageLines{Page: i + 1, Lines: lines}
		}(i, png)
	}
	wg.Wait()
	return documentFromPages(pages)
}

// OCRPageStream consumes numbered page images as they arrive and OCRs them in
// parallel against the document pool (never the SIM pool).
func OCRPageStream(ctx context.Context, proc Processor, pages <-chan convert.PageImage) DocumentResult {
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		results []PageLines
	)
	for img := range pages {
		if img.PNG == nil || img.Page < 1 {
			continue
		}
		wg.Add(1)
		go func(img convert.PageImage) {
			defer wg.Done()
			got := proc.ProcessLines(ctx, img.PNG)
			lines := got.Lines
			if lines == nil {
				lines = []string{}
			}
			mu.Lock()
			results = append(results, PageLines{Page: img.Page, Lines: lines})
			mu.Unlock()
		}(img)
	}
	wg.Wait()
	sort.Slice(results, func(i, j int) bool { return results[i].Page < results[j].Page })
	if len(results) == 0 {
		return DocumentResult{Pages: []PageLines{}, Error: "no pages to OCR"}
	}
	return documentFromPages(results)
}

func documentFromPages(pages []PageLines) DocumentResult {
	ok := false
	for _, p := range pages {
		if len(p.Lines) > 0 {
			ok = true
			break
		}
	}
	return DocumentResult{Pages: pages, ContentOK: ok}
}
