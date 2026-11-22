package ocr

// Stage-level profile of the general OCR path over a directory of real images.
// It reports where wall time goes (decode, detect, crop, recognize) across
// several runs per image, so optimizations target measured cost.
//
//   FASTOCR_TEST_MODELS=/path/to/models FASTOCR_PROFILE_DIR=~/Downloads \
//     go test ./internal/ocr -run TestProfileGeneralOCR -v -count=1
//
// Optional: FASTOCR_PROFILE_RUNS (default 5), FASTOCR_PROFILE_INTRA (default 1).

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"gocv.io/x/gocv"
)

type stageTimes struct {
	decode, det, detInfer, crop, rec time.Duration
	boxes, maxRecW                   int
	text                             string
}

func profileEnv(t *testing.T) (models string, images []string, runs, intra int) {
	models = os.Getenv("FASTOCR_TEST_MODELS")
	dir := os.Getenv("FASTOCR_PROFILE_DIR")
	if models == "" || dir == "" {
		t.Skip("set FASTOCR_TEST_MODELS and FASTOCR_PROFILE_DIR")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		switch strings.ToLower(filepath.Ext(e.Name())) {
		case ".jpg", ".jpeg", ".png":
			images = append(images, filepath.Join(dir, e.Name()))
		}
	}
	runs, intra = 5, 1
	if v, err := strconv.Atoi(os.Getenv("FASTOCR_PROFILE_RUNS")); err == nil && v > 0 {
		runs = v
	}
	if v, err := strconv.Atoi(os.Getenv("FASTOCR_PROFILE_INTRA")); err == nil && v > 0 {
		intra = v
	}
	return
}

// profileOnce mirrors processLines + RunOCR, timing each stage.
func profileOnce(eng *Engine, data []byte) (stageTimes, error) {
	var st stageTimes
	t0 := time.Now()
	img, err := decodeImage(data)
	st.decode = time.Since(t0)
	if err != nil {
		return st, err
	}
	defer img.Close()

	t1 := time.Now()
	boxes, detMS, err := eng.detect(img)
	st.det = time.Since(t1)
	st.detInfer = time.Duration(detMS) * time.Millisecond
	if err != nil {
		return st, err
	}
	sortReadingOrder(boxes)
	st.boxes = len(boxes)

	var lines []string
	for _, box := range boxes {
		c0 := time.Now()
		crop := rotateCropImage(img, box)
		st.crop += time.Since(c0)
		if crop.Empty() {
			continue
		}
		st.maxRecW = max(st.maxRecW, crop.Cols()*recHeight/max(crop.Rows(), 1))
		r0 := time.Now()
		text, _, err := eng.recognize(crop)
		st.rec += time.Since(r0)
		crop.Close()
		if err != nil {
			return st, err
		}
		if text = strings.TrimSpace(text); text != "" {
			lines = append(lines, text)
		}
	}
	st.text = strings.Join(lines, "\n")
	return st, nil
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func pct(xs []float64, p float64) float64 {
	s := slices.Clone(xs)
	slices.Sort(s)
	return s[min(len(s)-1, int(p*float64(len(s))))]
}

func TestProfileGeneralOCR(t *testing.T) {
	models, images, runs, intra := profileEnv(t)
	eng, err := newEngine(EngineConfig{ModelsDir: models, ModelSet: "auto", IntraThreads: intra, InterThreads: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	eng.keepSpaces = true

	t.Logf("runs=%d intra=%d images=%d", runs, intra, len(images))
	t.Logf("%-44s %8s %5s | %7s %7s %7s %7s %7s | %7s %7s %6s | %s",
		"image", "KB", "boxes", "decode", "det", "detinf", "crop", "rec", "total", "p90", "ms/box", "text")
	var all []float64
	for _, path := range images {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var tot, dec, det, inf, crop, rec []float64
		var first stageTimes
		for i := 0; i < runs+1; i++ { // run 0 is a warm-up, discarded
			st, err := profileOnce(eng, data)
			if err != nil {
				t.Logf("%-44s error: %v", filepath.Base(path), err)
				break
			}
			if i == 0 {
				first = st
				continue
			}
			if st.text != first.text {
				t.Errorf("%s: nondeterministic text across runs", path)
			}
			total := st.decode + st.det + st.crop + st.rec
			tot, dec, det, inf = append(tot, ms(total)), append(dec, ms(st.decode)), append(det, ms(st.det)), append(inf, ms(st.detInfer))
			crop, rec = append(crop, ms(st.crop)), append(rec, ms(st.rec))
		}
		if len(tot) == 0 {
			continue
		}
		all = append(all, tot...)
		perBox := 0.0
		if first.boxes > 0 {
			perBox = pct(rec, 0.5) / float64(first.boxes)
		}
		h := sha256.Sum256([]byte(first.text))
		name := filepath.Base(path)
		if len(name) > 44 {
			name = name[:41] + "..."
		}
		t.Logf("%-44s %8d %5d | %7.1f %7.1f %7.1f %7.1f %7.1f | %7.1f %7.1f %6.1f | %s",
			name, len(data)/1024, first.boxes, pct(dec, 0.5), pct(det, 0.5), pct(inf, 0.5), pct(crop, 0.5), pct(rec, 0.5),
			pct(tot, 0.5), pct(tot, 0.9), perBox, hex.EncodeToString(h[:4]))
	}
	if len(all) > 0 {
		t.Log(fmt.Sprintf("ALL: n=%d p50=%.1fms p90=%.1fms max=%.1fms", len(all), pct(all, 0.5), pct(all, 0.9), pct(all, 1)))
	}
}

// TestProfileBatchedRec compares sequential per-box recognition with
// recognizeBoxesBatched on the same detected boxes: time and text equality.
func TestProfileBatchedRec(t *testing.T) {
	models, images, runs, intra := profileEnv(t)
	eng, err := newEngine(EngineConfig{ModelsDir: models, ModelSet: "auto", IntraThreads: intra, InterThreads: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	eng.keepSpaces = true
	t.Logf("%-44s %5s | %8s %8s | %s", "image", "boxes", "seq", "batched", "same")
	var seqAll, batAll float64
	for _, path := range images {
		data, _ := os.ReadFile(path)
		img, err := decodeImage(data)
		if err != nil {
			continue
		}
		boxes, _, _ := eng.detect(img)
		sortReadingOrder(boxes)
		var seq, bat []float64
		var seqText, batText string
		for i := 0; i < runs+1; i++ {
			s0 := time.Now()
			var lines []string
			for _, b := range boxes {
				c := rotateCropImage(img, b)
				if c.Empty() {
					continue
				}
				txt, _, _ := eng.recognize(c)
				c.Close()
				if txt = strings.TrimSpace(txt); txt != "" {
					lines = append(lines, txt)
				}
			}
			seqText = strings.Join(lines, "\n")
			sd := time.Since(s0)
			b0 := time.Now()
			batText, _ = eng.recognizeBoxesBatched(img, boxes, 0)
			bd := time.Since(b0)
			if i > 0 {
				seq, bat = append(seq, ms(sd)), append(bat, ms(bd))
			}
		}
		img.Close()
		seqAll += pct(seq, 0.5)
		batAll += pct(bat, 0.5)
		name := filepath.Base(path)
		if len(name) > 44 {
			name = name[:41] + "..."
		}
		t.Logf("%-44s %5d | %8.1f %8.1f | %v", name, len(boxes), pct(seq, 0.5), pct(bat, 0.5), seqText == batText)
	}
	t.Logf("SUM of medians: seq=%.0fms batched=%.0fms", seqAll, batAll)
}

// TestProfileRecWidth measures one recognizer call as a function of input width.
func TestProfileRecWidth(t *testing.T) {
	models, _, runs, intra := profileEnv(t)
	eng, err := newEngine(EngineConfig{ModelsDir: models, ModelSet: "auto", IntraThreads: intra, InterThreads: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	src := gocv.NewMatWithSize(recHeight, 960, gocv.MatTypeCV8UC3)
	defer src.Close()
	src.SetTo(gocv.NewScalar(200, 200, 200, 0))
	for _, w := range []int{64, 128, 256, 320, 480, 640, 800, 960} {
		crop := src.Region(image.Rect(0, 0, w, recHeight))
		var xs []float64
		for i := 0; i < runs*4+1; i++ {
			t0 := time.Now()
			_, _, _ = eng.recognize(crop)
			if i > 0 {
				xs = append(xs, ms(time.Since(t0)))
			}
		}
		crop.Close()
		t.Logf("width=%4d p50=%6.1fms p90=%6.1fms per100px=%.1fms", w, pct(xs, 0.5), pct(xs, 0.9), pct(xs, 0.5)/float64(w)*100)
	}
}
