// Package convert rasterizes PDF and PPTX files to PNG pages via CLI tools.
// PDF: parallel pdftoppm shards. PPTX: soffice → PDF → same path. 150 DPI.
package convert

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

const DPI = 150

// pdfShardWorkers caps parallel pdftoppm processes for large PDFs.
const pdfShardWorkers = 6

// PageImage is one rasterized page ready for OCR.
type PageImage struct {
	Page int // 1-based
	PNG  []byte
}

type kind int

const (
	kindUnknown kind = iota
	kindPDF
	kindPPTX
)

// Pages rasterizes each PDF page or PPTX slide to a PNG at 150 DPI.
func Pages(ctx context.Context, data []byte, filename string) ([][]byte, error) {
	ch, errc := PagesStream(ctx, data, filename)
	var pages [][]byte
	byPage := map[int][]byte{}
	for p := range ch {
		byPage[p.Page] = p.PNG
	}
	if err := <-errc; err != nil {
		return nil, err
	}
	if len(byPage) == 0 {
		return nil, fmt.Errorf("pdftoppm produced no PNG pages")
	}
	pages = make([][]byte, len(byPage))
	for i := 1; i <= len(byPage); i++ {
		b, ok := byPage[i]
		if !ok {
			return nil, fmt.Errorf("missing page %d after convert", i)
		}
		pages[i-1] = b
	}
	return pages, nil
}

// PagesStream rasterizes pages and sends complete PNGs as each pdftoppm shard
// finishes, so OCR can overlap with remaining shards.
func PagesStream(ctx context.Context, data []byte, filename string) (<-chan PageImage, <-chan error) {
	return PagesStreamDPI(ctx, data, filename, DPI)
}

// PagesStreamDPI is like PagesStream but uses the specified DPI for rasterization.
func PagesStreamDPI(ctx context.Context, data []byte, filename string, dpi int) (<-chan PageImage, <-chan error) {
	if dpi <= 0 {
		dpi = DPI
	}
	out := make(chan PageImage, 16)
	errc := make(chan error, 1)
	go func() {
		defer close(out)
		defer close(errc)
		if len(data) == 0 {
			errc <- fmt.Errorf("empty file")
			return
		}
		var err error
		switch detect(data, filename) {
		case kindPDF:
			err = streamPDF(ctx, data, out, dpi)
		case kindPPTX:
			err = streamPPTX(ctx, data, out)
		default:
			err = fmt.Errorf("unsupported file type: need PDF or PPTX")
		}
		errc <- err
	}()
	return out, errc
}

func detect(data []byte, filename string) kind {
	trimmed := bytes.TrimSpace(data)
	if bytes.HasPrefix(trimmed, []byte("%PDF")) {
		return kindPDF
	}
	if isPPTX(data) {
		return kindPPTX
	}
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".pdf":
		return kindPDF
	case ".pptx", ".pptm", ".ppsx":
		return kindPPTX
	default:
		return kindUnknown
	}
}

func isPPTX(data []byte) bool {
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return false
	}
	for _, f := range r.File {
		if f.Name == "ppt/presentation.xml" || strings.HasPrefix(f.Name, "ppt/slides/") {
			return true
		}
	}
	return false
}

func streamPPTX(ctx context.Context, data []byte, out chan<- PageImage) error {
	bin, err := findBin("soffice", "libreoffice",
		"/usr/bin/soffice",
		"/usr/lib/libreoffice/program/soffice",
		"/Applications/LibreOffice.app/Contents/MacOS/soffice",
	)
	if err != nil {
		return fmt.Errorf("PPTX conversion requires LibreOffice: %w", err)
	}
	dir, err := os.MkdirTemp("", "ssp-pptx-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	profile, err := os.MkdirTemp("", "ssp-lo-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(profile)

	in := filepath.Join(dir, "in.pptx")
	if err := os.WriteFile(in, data, 0600); err != nil {
		return err
	}
	profileURI := url.URL{Scheme: "file", Path: profile}
	cmd := exec.CommandContext(ctx, bin,
		"--headless", "--norestore", "--nolockcheck",
		"--nodefault", "--nofirststartwizard",
		"-env:UserInstallation="+profileURI.String(),
		"--convert-to", "pdf",
		"--outdir", dir,
		in,
	)
	if outBytes, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("soffice: %w: %s", err, strings.TrimSpace(string(outBytes)))
	}
	pdfPath := filepath.Join(dir, "in.pdf")
	pdf, err := os.ReadFile(pdfPath)
	if err != nil {
		return fmt.Errorf("soffice produced no PDF: %w", err)
	}
	return streamPDF(ctx, pdf, out, DPI)
}

func streamPDF(ctx context.Context, data []byte, out chan<- PageImage, dpi int) error {
	bin, err := findBin("pdftoppm", "/usr/bin/pdftoppm", "/opt/homebrew/bin/pdftoppm")
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "ssp-pdf-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)

	in := filepath.Join(dir, "in.pdf")
	if err := os.WriteFile(in, data, 0600); err != nil {
		return err
	}

	pageCount := pdfPageCount(ctx, in)
	workers := pdfShardWorkers
	if pageCount > 0 && pageCount < workers {
		workers = pageCount
	}
	if workers < 1 {
		workers = 1
	}
	prefix := filepath.Join(dir, "page")

	if pageCount <= 0 || workers <= 1 {
		cmd := exec.CommandContext(ctx, bin, "-png", "-r", strconv.Itoa(dpi), in, prefix)
		if outBytes, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("pdftoppm: %w: %s", err, strings.TrimSpace(string(outBytes)))
		}
		return emitAllPages(ctx, dir, out)
	}

	type shard struct{ from, to int }
	shards := make([]shard, 0, workers)
	chunk := (pageCount + workers - 1) / workers
	for start := 1; start <= pageCount; start += chunk {
		end := start + chunk - 1
		if end > pageCount {
			end = pageCount
		}
		shards = append(shards, shard{from: start, to: end})
	}

	var (
		wg       sync.WaitGroup
		errOnce  sync.Once
		firstErr error
	)
	for _, s := range shards {
		wg.Add(1)
		go func(s shard) {
			defer wg.Done()
			cmd := exec.CommandContext(ctx, bin,
				"-png", "-r", strconv.Itoa(dpi),
				"-f", strconv.Itoa(s.from),
				"-l", strconv.Itoa(s.to),
				in, prefix,
			)
			if outBytes, err := cmd.CombinedOutput(); err != nil {
				errOnce.Do(func() {
					firstErr = fmt.Errorf("pdftoppm pages %d-%d: %w: %s", s.from, s.to, err, strings.TrimSpace(string(outBytes)))
				})
				return
			}
			// Emit as soon as this shard finishes so OCR can overlap remaining shards.
			if emitErr := emitPageRange(ctx, dir, s.from, s.to, out); emitErr != nil {
				errOnce.Do(func() { firstErr = emitErr })
			}
		}(s)
	}
	wg.Wait()
	return firstErr
}

func emitAllPages(ctx context.Context, dir string, out chan<- PageImage) error {
	matches, err := filepath.Glob(filepath.Join(dir, "page-*.png"))
	if err != nil {
		return err
	}
	if len(matches) == 0 {
		return fmt.Errorf("pdftoppm produced no PNG pages")
	}
	type item struct {
		n int
		p string
	}
	items := make([]item, 0, len(matches))
	for _, path := range matches {
		items = append(items, item{n: pageNum(path, "page"), p: path})
	}
	for i := 0; i < len(items); i++ {
		for j := i + 1; j < len(items); j++ {
			if items[j].n < items[i].n {
				items[i], items[j] = items[j], items[i]
			}
		}
	}
	for _, it := range items {
		b, err := os.ReadFile(it.p)
		if err != nil {
			return err
		}
		if !isCompletePNG(b) {
			return fmt.Errorf("incomplete PNG for page %d", it.n)
		}
		select {
		case out <- PageImage{Page: it.n, PNG: b}:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func emitPageRange(ctx context.Context, dir string, from, to int, out chan<- PageImage) error {
	for n := from; n <= to; n++ {
		candidates := []string{
			filepath.Join(dir, fmt.Sprintf("page-%d.png", n)),
			filepath.Join(dir, fmt.Sprintf("page-%02d.png", n)),
			filepath.Join(dir, fmt.Sprintf("page-%03d.png", n)),
		}
		var b []byte
		for _, path := range candidates {
			data, err := os.ReadFile(path)
			if err == nil && isCompletePNG(data) {
				b = data
				break
			}
		}
		if b == nil {
			return fmt.Errorf("missing PNG for page %d", n)
		}
		select {
		case out <- PageImage{Page: n, PNG: b}:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func isCompletePNG(b []byte) bool {
	if len(b) < 24 || !bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")) {
		return false
	}
	return bytes.Contains(b[len(b)-12:], []byte("IEND"))
}

func pdfPageCount(ctx context.Context, pdfPath string) int {
	bin, err := findBin("pdfinfo", "/usr/bin/pdfinfo", "/opt/homebrew/bin/pdfinfo")
	if err != nil {
		return 0
	}
	cmd := exec.CommandContext(ctx, bin, pdfPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "Pages:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				n, _ := strconv.Atoi(fields[1])
				return n
			}
		}
	}
	return 0
}

func pageNum(path, stem string) int {
	base := strings.TrimSuffix(filepath.Base(path), ".png")
	_, rest, ok := strings.Cut(base, stem+"-")
	if !ok {
		return 0
	}
	n, _ := strconv.Atoi(rest)
	return n
}

func findBin(name string, extra ...string) (string, error) {
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	for _, c := range extra {
		if c == name {
			continue
		}
		if p, err := exec.LookPath(c); err == nil {
			return p, nil
		}
		if _, err := os.Stat(c); err == nil {
			return c, nil
		}
	}
	return "", fmt.Errorf("%s not found on PATH", name)
}
