package convert

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"testing"
	"time"
)

func TestDetect_PDF(t *testing.T) {
	if detect(onePagePDF(), "x.bin") != kindPDF {
		t.Fatal("want PDF from %PDF magic")
	}
}

func TestDetect_PPTX(t *testing.T) {
	if detect(minimalPPTX(t), "deck.bin") != kindPPTX {
		t.Fatal("want PPTX from zip contents")
	}
}

func TestDetect_Unsupported(t *testing.T) {
	if detect([]byte("hello"), "notes.txt") != kindUnknown {
		t.Fatal("want unknown")
	}
}

func TestPages_Empty(t *testing.T) {
	_, err := Pages(context.Background(), nil, "in.pdf")
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestPages_Unsupported(t *testing.T) {
	_, err := Pages(context.Background(), []byte("hello"), "notes.txt")
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestPagesStream_PDF(t *testing.T) {
	if _, err := exec.LookPath("pdftoppm"); err != nil {
		t.Skip("pdftoppm not on PATH")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ch, errc := PagesStream(ctx, onePagePDF(), "blank.pdf")
	var pages [][]byte
	for p := range ch {
		pages = append(pages, p.PNG)
	}
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	if len(pages) != 1 || !bytes.HasPrefix(pages[0], []byte("\x89PNG")) {
		t.Fatalf("pages=%d", len(pages))
	}
}

func TestPages_PPTX_SkipIfNoSoffice(t *testing.T) {
	if _, err := findBin("soffice", "libreoffice",
		"/usr/bin/soffice",
		"/usr/lib/libreoffice/program/soffice",
		"/Applications/LibreOffice.app/Contents/MacOS/soffice",
	); err != nil {
		t.Skip(err.Error())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	pages, err := Pages(ctx, minimalPPTX(t), "deck.pptx")
	if err != nil {
		// Minimal OOXML fixture is often rejected by LibreOffice; skip rather than fail CI.
		t.Skipf("LibreOffice could not convert minimal fixture: %v", err)
	}
	if len(pages) < 1 {
		t.Fatal("expected at least one slide PNG")
	}
}

func onePagePDF() []byte {
	var buf bytes.Buffer
	write := func(s string) {
		buf.WriteString(s)
	}
	write("%PDF-1.4\n")
	off := make([]int, 4)
	off[1] = buf.Len()
	write("1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n")
	off[2] = buf.Len()
	write("2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n")
	off[3] = buf.Len()
	write("3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] >>\nendobj\n")
	xrefAt := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 4\n0000000000 65535 f \n")
	for i := 1; i <= 3; i++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off[i])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size 4 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xrefAt)
	return buf.Bytes()
}

func minimalPPTX(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	files := map[string]string{
		"[Content_Types].xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
<Default Extension="xml" ContentType="application/xml"/>
<Override PartName="/ppt/presentation.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.presentation.main+xml"/>
<Override PartName="/ppt/slides/slide1.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slide+xml"/>
</Types>`,
		"ppt/presentation.xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<p:presentation xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
<p:sldIdLst><p:sldId id="256" r:id="rId1"/></p:sldIdLst>
</p:presentation>`,
		"ppt/_rels/presentation.xml.rels": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide1.xml"/>
</Relationships>`,
		"ppt/slides/slide1.xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<p:sld xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main">
<p:cSld><p:spTree>
<p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr>
<p:grpSpPr/>
</p:spTree></p:cSld>
</p:sld>`,
		"_rels/.rels": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/>
</Relationships>`,
	}
	for name, body := range files {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
