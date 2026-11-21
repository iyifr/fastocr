package ocr

import (
	"fmt"
	"image"
	"log"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	ort "github.com/yalue/onnxruntime_go"
	"gocv.io/x/gocv"
)

// EngineConfig holds paths and runtime options for the OCR engine.
type EngineConfig struct {
	ModelsDir    string
	ModelSet     string // auto, ppocrv5, ppocrv4, hybrid
	DetModel     string
	RecModel     string
	DictPath     string
	IntraThreads int
	InterThreads int
	DocMode      bool // enables batched recognition + lower det resolution for document OCR
}

// Engine wraps ONNX Runtime sessions for PP-OCR detection and recognition.
type Engine struct {
	detSess       *ortSession
	recSess       *ortSession
	dict          []string
	recNumClasses int
	detBoxScale   int
	modelSet      string
	detPath       string
	recPath       string
	dictPath      string

	// DB detection post-processing parameters (Paddle defaults).
	detThresh    float32
	boxThresh    float32
	unclipRatio  float32
	minSize      int
	limitSideLen int

	// recMaxW caps the recognition input width so long serial lines are not
	// truncated while still bounding per-box inference cost.
	recMaxW int

	// docMode enables width-bucketed batch recognition for document OCR.
	docMode bool
	// keepSpaces is set per call by detectAndRecognize for general OCR.
	keepSpaces bool
}

const recHeight = 48

// NewEngine initializes a single shared ONNX engine (one det+rec session pair).
func NewEngine(cfg EngineConfig) (*Engine, error) {
	return newEngine(cfg)
}

func newEngine(cfg EngineConfig) (*Engine, error) {
	resolved, err := resolveModelPaths(cfg)
	if err != nil {
		return nil, err
	}
	log.Printf("[ocr] loading models set=%s det=%s rec=%s", resolved.Set, resolved.DetPath, resolved.RecPath)

	if err := acquireORTEnvironment(cfg.ModelsDir); err != nil {
		return nil, fmt.Errorf("initialize ONNX Runtime: %w", err)
	}

	opts, err := ort.NewSessionOptions()
	if err != nil {
		return nil, fmt.Errorf("create session options: %w", err)
	}
	defer opts.Destroy()

	intra := cfg.IntraThreads
	if intra <= 0 {
		intra = 4
	}
	inter := cfg.InterThreads
	if inter <= 0 {
		inter = 1
	}
	if err := opts.SetIntraOpNumThreads(intra); err != nil {
		return nil, fmt.Errorf("set intra threads: %w", err)
	}
	if err := opts.SetInterOpNumThreads(inter); err != nil {
		return nil, fmt.Errorf("set inter threads: %w", err)
	}

	log.Printf("[ocr] opening detection session (this may take a minute on first load)...")
	detSess, err := openORTSession(resolved.DetPath, detInputCandidates, detOutputCandidates, opts)
	if err != nil {
		return nil, fmt.Errorf("load detection model: %w", err)
	}
	log.Printf("[ocr] detection model=%s input=%s output=%s", resolved.DetPath, detSess.inputName, detSess.outputName)

	boxScale, err := probeDetectionBoxScale(detSess)
	if err != nil {
		detSess.destroy()
		return nil, fmt.Errorf("validate detection model: %w", err)
	}
	log.Printf("[ocr] detection box scale=%dx (image size / map size)", boxScale)

	log.Printf("[ocr] opening recognition session...")
	recSess, err := openORTSession(resolved.RecPath, recInputCandidates, recOutputCandidates, opts)
	if err != nil {
		detSess.destroy()
		return nil, fmt.Errorf("load recognition model: %w", err)
	}
	log.Printf("[ocr] recognition model=%s input=%s output=%s", resolved.RecPath, recSess.inputName, recSess.outputName)

	dict, err := loadDictionary(resolved.DictPath)
	if err != nil {
		detSess.destroy()
		recSess.destroy()
		return nil, fmt.Errorf("load dictionary: %w", err)
	}
	log.Printf("[ocr] dictionary=%s entries=%d", resolved.DictPath, len(dict))

	numClasses, err := probeRecognitionClasses(recSess)
	if err != nil {
		detSess.destroy()
		recSess.destroy()
		return nil, fmt.Errorf("validate recognition model: %w", err)
	}
	if err := validateRecognitionShape(numClasses, len(dict)); err != nil {
		detSess.destroy()
		recSess.destroy()
		return nil, err
	}

	log.Printf("[ocr] model set=%s det=%s rec=%s dict=%s classes=%d", resolved.Set, filepath.Base(resolved.DetPath), filepath.Base(resolved.RecPath), filepath.Base(resolved.DictPath), numClasses)

	eng := &Engine{
		detSess:       detSess,
		recSess:       recSess,
		dict:          dict,
		recNumClasses: numClasses,
		detBoxScale:   boxScale,
		modelSet:      resolved.Set,
		detPath:       resolved.DetPath,
		recPath:       resolved.RecPath,
		dictPath:      resolved.DictPath,
		detThresh:     0.3,
		boxThresh:     0.6,
		unclipRatio:   1.5,
		minSize:       3,
		limitSideLen:  960,
		recMaxW:       960,
		docMode:       cfg.DocMode,
	}
	if eng.docMode {
		eng.boxThresh = 0.7
		log.Printf("[ocr] doc-mode engine: boxThresh=%.1f", eng.boxThresh)
	}
	return eng, nil
}

func findORTLib(modelsDir string) string {
	candidates := []string{
		os.Getenv("ORT_LIB_PATH"),
		filepath.Join(modelsDir, "libonnxruntime.dylib"),
		filepath.Join(modelsDir, "libonnxruntime.so"),
	}
	for _, p := range candidates {
		if p != "" {
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	return ""
}

func loadDictionary(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(data), "\n")
	dict := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		dict = append(dict, line)
	}
	if len(dict) == 0 {
		return nil, fmt.Errorf("dictionary is empty: %s", path)
	}
	return dict, nil
}

// Close releases ONNX Runtime sessions and decrements the shared environment ref.
func (e *Engine) Close() error {
	if e == nil {
		return nil
	}
	e.closeSessions()
	return releaseORTEnvironment()
}

func (e *Engine) closeSessions() {
	if e == nil {
		return
	}
	if e.detSess != nil {
		e.detSess.destroy()
		e.detSess = nil
	}
	if e.recSess != nil {
		e.recSess.destroy()
		e.recSess = nil
	}
}

// DetectAndRecognize runs detection and recognition, returning one string per text line.
func (e *Engine) DetectAndRecognize(img gocv.Mat) ([]string, error) {
	text, err := e.RunOCR(img)
	if err != nil {
		return nil, err
	}
	if text == "" {
		return nil, nil
	}
	raw := strings.Split(text, "\n")
	lines := make([]string, 0, len(raw))
	for _, line := range raw {
		line = strings.TrimSpace(line)
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines, nil
}

// RunOCR performs detection + recognition on a BGR image and returns joined text lines.
func (e *Engine) RunOCR(img gocv.Mat) (string, error) {
	boxes, detMS, err := e.detect(img)
	if err != nil {
		return "", err
	}
	if len(boxes) == 0 {
		log.Printf("[ocr] no text regions detected (det_ms=%d)", detMS)
		return "", nil
	}

	sortReadingOrder(boxes)

	recStart := time.Now()
	var lines []string
	for _, box := range boxes {
		crop := rotateCropImage(img, box)
		if crop.Empty() {
			continue
		}
		text, _, err := e.recognize(crop)
		crop.Close()
		if err != nil {
			log.Printf("[ocr] recognition error: %v", err)
			continue
		}
		text = strings.TrimSpace(text)
		if text != "" {
			lines = append(lines, text)
		}
	}
	recMS := time.Since(recStart).Milliseconds()
	log.Printf("[ocr] det_ms=%d rec_ms=%d box_count=%d lines=%d", detMS, recMS, len(boxes), len(lines))
	return strings.Join(lines, "\n"), nil
}

// sortReadingOrder orders boxes top-to-bottom, then left-to-right by top-left corner.
func sortReadingOrder(boxes []quad) {
	sort.Slice(boxes, func(i, j int) bool {
		yi, yj := boxes[i].pts[0].y, boxes[j].pts[0].y
		if math.Abs(float64(yi-yj)) > 10 {
			return yi < yj
		}
		return boxes[i].pts[0].x < boxes[j].pts[0].x
	})
}

// point2f is a float coordinate in image space.
type point2f struct {
	x, y float32
}

// quad is an oriented text box with 4 corners ordered tl, tr, br, bl.
type quad struct {
	pts   [4]point2f
	score float32
}

// detect runs DB detection and returns oriented boxes in original image coords
// plus detection wall-clock time in milliseconds.
func (e *Engine) detect(img gocv.Mat) ([]quad, int64, error) {
	h0, w0 := img.Rows(), img.Cols()
	if h0 == 0 || w0 == 0 {
		return nil, 0, fmt.Errorf("empty image")
	}

	limit := e.limitSideLen
	if limit <= 0 {
		limit = 960
	}
	scale := 1.0
	rw, rh := w0, h0
	if max(w0, h0) > limit {
		scale = float64(limit) / float64(max(w0, h0))
		rw = int(float64(w0) * scale)
		rh = int(float64(h0) * scale)
	}

	resized := gocv.NewMat()
	defer resized.Close()
	gocv.Resize(img, &resized, image.Pt(rw, rh), 0, 0, gocv.InterpolationLinear)

	paddedW := (rw + 31) / 32 * 32
	paddedH := (rh + 31) / 32 * 32
	padded := gocv.NewMatWithSize(paddedH, paddedW, gocv.MatTypeCV8UC3)
	defer padded.Close()
	padded.SetTo(gocv.NewScalar(0, 0, 0, 0))
	region := padded.Region(image.Rect(0, 0, rw, rh))
	resized.CopyTo(&region)
	region.Close()

	inputData := matToDetInput(padded)
	inputShape := ort.NewShape(1, 3, int64(paddedH), int64(paddedW))
	inputTensor, err := ort.NewTensor(inputShape, inputData)
	if err != nil {
		return nil, 0, fmt.Errorf("create det input tensor: %w", err)
	}
	defer inputTensor.Destroy()

	start := time.Now()
	// Let ONNX Runtime allocate the output so we read the true map shape
	// instead of guessing it (v3 det is 1/4 scale, v5 server det is full res).
	outputs := []ort.Value{nil}
	if err := e.detSess.session.Run([]ort.Value{inputTensor}, outputs); err != nil {
		return nil, 0, fmt.Errorf("det inference: %w", err)
	}
	detMS := time.Since(start).Milliseconds()
	out := outputs[0]
	defer out.Destroy()

	ft, ok := out.(*ort.Tensor[float32])
	if !ok {
		return nil, detMS, fmt.Errorf("unexpected det output type %T", out)
	}
	oshape := ft.GetShape()
	if len(oshape) < 2 {
		return nil, detMS, fmt.Errorf("unexpected det output rank %d (shape %v)", len(oshape), oshape)
	}
	outH := int(oshape[len(oshape)-2])
	outW := int(oshape[len(oshape)-1])
	probMap := ft.GetData()
	if outH <= 0 || outW <= 0 || len(probMap) < outH*outW {
		return nil, detMS, fmt.Errorf("invalid det output map %dx%d (data=%d)", outW, outH, len(probMap))
	}

	// Map-space coordinate -> original image coordinate factors.
	sx := float64(paddedW) / float64(outW) / scale
	sy := float64(paddedH) / float64(outH) / scale

	boxes := dbBoxesFromBitmap(probMap, outW, outH, e.detThresh, e.boxThresh, e.unclipRatio, e.minSize, sx, sy, w0, h0)
	return boxes, detMS, nil
}

// dbBoxesFromBitmap reproduces PaddleOCR's DBPostProcess.boxes_from_bitmap:
// threshold the probability map, find contours, keep boxes whose mean
// probability exceeds boxThresh, then unclip and rescale to original coords.
func dbBoxesFromBitmap(prob []float32, w, h int, thresh, boxThresh, unclip float32, minSize int, sx, sy float64, ow, oh int) []quad {
	bitmap := gocv.NewMatWithSize(h, w, gocv.MatTypeCV8U)
	defer bitmap.Close()
	for y := 0; y < h; y++ {
		row := y * w
		for x := 0; x < w; x++ {
			if prob[row+x] > thresh {
				bitmap.SetUCharAt(y, x, 255)
			}
		}
	}

	contours := gocv.FindContours(bitmap, gocv.RetrievalExternal, gocv.ChainApproxSimple)
	defer contours.Close()

	const maxCandidates = 1000
	n := contours.Size()
	if n > maxCandidates {
		n = maxCandidates
	}

	var boxes []quad
	for i := 0; i < n; i++ {
		cnt := contours.At(i)
		if cnt.Size() < 4 {
			continue
		}
		rr := gocv.MinAreaRect2f(cnt)
		if minFloat32(rr.Width, rr.Height) < float32(minSize) {
			continue
		}

		score := boxScoreFast(prob, w, h, rr)
		if score < boxThresh {
			continue
		}

		expanded := unclipRect(rr, unclip)
		ordered := order4pts(expanded[:])

		var q quad
		q.score = score
		for k := 0; k < 4; k++ {
			q.pts[k] = point2f{
				x: float32(clampF(float64(ordered[k].x)*sx, 0, float64(ow-1))),
				y: float32(clampF(float64(ordered[k].y)*sy, 0, float64(oh-1))),
			}
		}
		boxes = append(boxes, q)
	}
	return boxes
}

// boxScoreFast returns the mean probability of the pixels that fall inside the
// rotated rectangle (PaddleOCR's box_score_fast). Masking to the oriented box
// (rather than its axis-aligned bounding box) is essential: long, slightly
// rotated text lines would otherwise be diluted by background corners.
func boxScoreFast(prob []float32, w, h int, rr gocv.RotatedRect2f) float32 {
	corners := rectCorners(rr, 0)
	xmin := clampInt(int(math.Floor(float64(minOf4(corners[0].x, corners[1].x, corners[2].x, corners[3].x)))), 0, w-1)
	xmax := clampInt(int(math.Ceil(float64(maxOf4(corners[0].x, corners[1].x, corners[2].x, corners[3].x)))), 0, w-1)
	ymin := clampInt(int(math.Floor(float64(minOf4(corners[0].y, corners[1].y, corners[2].y, corners[3].y)))), 0, h-1)
	ymax := clampInt(int(math.Ceil(float64(maxOf4(corners[0].y, corners[1].y, corners[2].y, corners[3].y)))), 0, h-1)

	a := rr.Angle * math.Pi / 180.0
	ux, uy := math.Cos(a), math.Sin(a)
	vx, vy := -math.Sin(a), math.Cos(a)
	cx, cy := float64(rr.Center.X), float64(rr.Center.Y)
	hw := float64(rr.Width)/2 + 0.5
	hh := float64(rr.Height)/2 + 0.5

	var sum float32
	var count int
	for yy := ymin; yy <= ymax; yy++ {
		row := yy * w
		dy := float64(yy) - cy
		for xx := xmin; xx <= xmax; xx++ {
			dx := float64(xx) - cx
			lx := dx*ux + dy*uy
			ly := dx*vx + dy*vy
			if math.Abs(lx) <= hw && math.Abs(ly) <= hh {
				sum += prob[row+xx]
				count++
			}
		}
	}
	if count == 0 {
		return 0
	}
	return sum / float32(count)
}

// rectCorners reconstructs the 4 corners of a rotated rect from its
// center/size/angle, optionally growing each half-extent by `expand`.
//
// NOTE: gocv v0.40.0's RotatedRect2f.Points field is corrupt (it reads float
// corner data as ints), so we must derive corners from the (correct)
// center/width/height/angle fields instead.
func rectCorners(rr gocv.RotatedRect2f, expand float64) [4]point2f {
	a := rr.Angle * math.Pi / 180.0
	ux, uy := math.Cos(a), math.Sin(a)
	vx, vy := -math.Sin(a), math.Cos(a)
	cx, cy := float64(rr.Center.X), float64(rr.Center.Y)
	hw := float64(rr.Width)/2 + expand
	hh := float64(rr.Height)/2 + expand

	mk := func(sw, sh float64) point2f {
		return point2f{
			x: float32(cx + sw*hw*ux + sh*hh*vx),
			y: float32(cy + sw*hw*uy + sh*hh*vy),
		}
	}
	return [4]point2f{
		mk(-1, -1),
		mk(1, -1),
		mk(1, 1),
		mk(-1, 1),
	}
}

// unclipRect expands a rotated rect outward by the Paddle unclip distance
// (area * ratio / perimeter) and returns the expanded corners.
func unclipRect(rr gocv.RotatedRect2f, ratio float32) [4]point2f {
	W := float64(rr.Width)
	H := float64(rr.Height)
	length := 2 * (W + H)
	var d float64
	if length > 0 {
		d = W * H * float64(ratio) / length
	}
	return rectCorners(rr, d)
}

// order4pts orders 4 points clockwise starting from the top-left corner.
func order4pts(in []point2f) [4]point2f {
	p := []point2f{in[0], in[1], in[2], in[3]}
	sort.Slice(p, func(i, j int) bool { return p[i].x < p[j].x })
	left := p[:2]
	right := p[2:]
	if left[0].y > left[1].y {
		left[0], left[1] = left[1], left[0]
	}
	if right[0].y > right[1].y {
		right[0], right[1] = right[1], right[0]
	}
	// tl, tr, br, bl
	return [4]point2f{left[0], right[0], right[1], left[1]}
}

// rotateCropImage warps an oriented quad to an upright crop (Paddle parity).
func rotateCropImage(img gocv.Mat, q quad) gocv.Mat {
	tl, tr, br, bl := q.pts[0], q.pts[1], q.pts[2], q.pts[3]
	cw := int(math.Round(math.Max(dist2f(tl, tr), dist2f(bl, br))))
	ch := int(math.Round(math.Max(dist2f(tl, bl), dist2f(tr, br))))
	if cw < 3 || ch < 3 {
		return gocv.NewMat()
	}

	src := gocv.NewPoint2fVectorFromPoints([]gocv.Point2f{
		{X: tl.x, Y: tl.y},
		{X: tr.x, Y: tr.y},
		{X: br.x, Y: br.y},
		{X: bl.x, Y: bl.y},
	})
	defer src.Close()
	dst := gocv.NewPoint2fVectorFromPoints([]gocv.Point2f{
		{X: 0, Y: 0},
		{X: float32(cw), Y: 0},
		{X: float32(cw), Y: float32(ch)},
		{X: 0, Y: float32(ch)},
	})
	defer dst.Close()

	M := gocv.GetPerspectiveTransform2f(src, dst)
	defer M.Close()

	out := gocv.NewMat()
	gocv.WarpPerspective(img, &out, M, image.Pt(cw, ch))

	// Vertical text: rotate so the recognizer sees a horizontal line.
	if float64(out.Rows())/float64(out.Cols()) >= 1.5 {
		rotated := gocv.NewMat()
		gocv.Rotate(out, &rotated, gocv.Rotate90Clockwise)
		out.Close()
		return rotated
	}
	return out
}

func (e *Engine) recognize(crop gocv.Mat) (string, float32, error) {
	h, w := crop.Rows(), crop.Cols()
	if h == 0 || w == 0 {
		return "", 0, nil
	}

	aspect := float64(w) / float64(h)
	targetW := int(math.Ceil(float64(recHeight) * aspect))
	if targetW < 8 {
		targetW = 8
	}
	maxW := e.recMaxW
	if maxW <= 0 {
		maxW = 960
	}
	if targetW > maxW {
		targetW = maxW
	}

	resized := gocv.NewMat()
	defer resized.Close()
	gocv.Resize(crop, &resized, image.Pt(targetW, recHeight), 0, 0, gocv.InterpolationLinear)

	paddedW := (targetW + 7) / 8 * 8
	padded := gocv.NewMatWithSize(recHeight, paddedW, gocv.MatTypeCV8UC3)
	defer padded.Close()
	padded.SetTo(gocv.NewScalar(0, 0, 0, 0))
	recRegion := padded.Region(image.Rect(0, 0, targetW, recHeight))
	resized.CopyTo(&recRegion)
	recRegion.Close()

	inputData := matToRecInput(padded)
	inputShape := ort.NewShape(1, 3, recHeight, int64(paddedW))
	inputTensor, err := ort.NewTensor(inputShape, inputData)
	if err != nil {
		return "", 0, err
	}
	defer inputTensor.Destroy()

	outputs := []ort.Value{nil}
	if err := e.recSess.session.Run([]ort.Value{inputTensor}, outputs); err != nil {
		return "", 0, err
	}
	out := outputs[0]
	defer out.Destroy()

	ft, ok := out.(*ort.Tensor[float32])
	if !ok {
		return "", 0, fmt.Errorf("unexpected rec output type %T", out)
	}
	outShape := ft.GetShape()
	if len(outShape) != 3 {
		return "", 0, fmt.Errorf("unexpected rec output rank %d (shape %v)", len(outShape), outShape)
	}
	seqLen := int(outShape[1])
	numClasses := int(outShape[2])
	return ctcGreedyDecode(ft.GetData(), seqLen, numClasses, e.dict, e.docMode || e.keepSpaces)
}

// recognizeBoxesBatched crops all boxes, groups by width bucket, and runs
// batched ONNX recognition — one Run per bucket instead of per box.
func (e *Engine) recognizeBoxesBatched(img gocv.Mat, boxes []quad, detMS int64) (string, error) {
	recStart := time.Now()

	const bucketSize = 32 // quantize padded widths to 32px

	type cropInfo struct {
		boxIdx  int
		padded  gocv.Mat
		bucketW int
	}

	crops := make([]cropInfo, 0, len(boxes))
	for i, box := range boxes {
		crop := rotateCropImage(img, box)
		if crop.Empty() {
			continue
		}
		h, w := crop.Rows(), crop.Cols()
		if h == 0 || w == 0 {
			crop.Close()
			continue
		}

		aspect := float64(w) / float64(h)
		targetW := int(math.Ceil(float64(recHeight) * aspect))
		if targetW < 8 {
			targetW = 8
		}
		maxW := e.recMaxW
		if maxW <= 0 {
			maxW = 960
		}
		if targetW > maxW {
			targetW = maxW
		}

		paddedW := (targetW + 7) / 8 * 8
		bucketW := (paddedW + bucketSize - 1) / bucketSize * bucketSize

		resized := gocv.NewMat()
		gocv.Resize(crop, &resized, image.Pt(targetW, recHeight), 0, 0, gocv.InterpolationLinear)
		crop.Close()

		padded := gocv.NewMatWithSize(recHeight, bucketW, gocv.MatTypeCV8UC3)
		padded.SetTo(gocv.NewScalar(0, 0, 0, 0))
		region := padded.Region(image.Rect(0, 0, targetW, recHeight))
		resized.CopyTo(&region)
		region.Close()
		resized.Close()

		crops = append(crops, cropInfo{boxIdx: i, padded: padded, bucketW: bucketW})
	}
	defer func() {
		for _, c := range crops {
			c.padded.Close()
		}
	}()

	if len(crops) == 0 {
		log.Printf("[ocr] det_ms=%d rec_ms=0 box_count=%d lines=0 (batched, no crops)", detMS, len(boxes))
		return "", nil
	}

	// Group by bucket width.
	buckets := map[int][]int{} // bucketW → indices into crops
	for i, c := range crops {
		buckets[c.bucketW] = append(buckets[c.bucketW], i)
	}

	results := make([]string, len(boxes))

	for bucketW, indices := range buckets {
		batchSize := len(indices)
		pixPerImage := 3 * recHeight * bucketW
		batchData := make([]float32, batchSize*pixPerImage)

		for b, ci := range indices {
			single := matToRecInput(crops[ci].padded)
			copy(batchData[b*pixPerImage:], single)
		}

		inputShape := ort.NewShape(int64(batchSize), 3, recHeight, int64(bucketW))
		inputTensor, err := ort.NewTensor(inputShape, batchData)
		if err != nil {
			return "", fmt.Errorf("batch rec tensor: %w", err)
		}

		outputs := []ort.Value{nil}
		err = e.recSess.session.Run([]ort.Value{inputTensor}, outputs)
		inputTensor.Destroy()
		if err != nil {
			return "", fmt.Errorf("batch rec run: %w", err)
		}

		out := outputs[0]
		ft, ok := out.(*ort.Tensor[float32])
		if !ok {
			out.Destroy()
			return "", fmt.Errorf("unexpected batch rec output type %T", out)
		}
		outShape := ft.GetShape()
		if len(outShape) != 3 {
			out.Destroy()
			return "", fmt.Errorf("unexpected batch rec output rank %d (shape %v)", len(outShape), outShape)
		}
		seqLen := int(outShape[1])
		numClasses := int(outShape[2])
		allData := ft.GetData()

		for b, ci := range indices {
			offset := b * seqLen * numClasses
			text, _, _ := ctcGreedyDecode(allData[offset:offset+seqLen*numClasses], seqLen, numClasses, e.dict, e.docMode || e.keepSpaces)
			text = strings.TrimSpace(text)
			results[crops[ci].boxIdx] = text
		}
		out.Destroy()
	}

	var lines []string
	for _, text := range results {
		if text != "" {
			lines = append(lines, text)
		}
	}

	recMS := time.Since(recStart).Milliseconds()
	log.Printf("[ocr] det_ms=%d rec_ms=%d box_count=%d lines=%d (batched, buckets=%d)", detMS, recMS, len(boxes), len(lines), len(buckets))
	return strings.Join(lines, "\n"), nil
}

// The class after the dictionary is PaddleOCR's space (use_space_char).
func ctcGreedyDecode(data []float32, seqLen, numClasses int, dict []string, keepSpaces bool) (string, float32, error) {
	var text strings.Builder
	prevIdx := -1
	var confSum float32
	var confCount int

	for t := 0; t < seqLen; t++ {
		offset := t * numClasses
		maxIdx := 0
		maxProb := data[offset]
		for c := 1; c < numClasses; c++ {
			if data[offset+c] > maxProb {
				maxProb = data[offset+c]
				maxIdx = c
			}
		}
		if maxIdx != 0 && maxIdx != prevIdx {
			charIdx := maxIdx - 1
			if charIdx >= 0 && charIdx < len(dict) {
				text.WriteString(dict[charIdx])
				confSum += maxProb
				confCount++
			} else if keepSpaces && charIdx == len(dict) {
				text.WriteByte(' ')
			}
		}
		prevIdx = maxIdx
	}

	conf := float32(0)
	if confCount > 0 {
		conf = confSum / float32(confCount)
	}
	return text.String(), conf, nil
}

// --- small numeric helpers ---

func dist2f(a, b point2f) float64 {
	dx := float64(a.x - b.x)
	dy := float64(a.y - b.y)
	return math.Sqrt(dx*dx + dy*dy)
}

func clampF(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func minFloat32(a, b float32) float32 {
	if a < b {
		return a
	}
	return b
}

func minOf4(a, b, c, d float32) float32 {
	return minFloat32(minFloat32(a, b), minFloat32(c, d))
}

func maxOf4(a, b, c, d float32) float32 {
	m := a
	for _, v := range []float32{b, c, d} {
		if v > m {
			m = v
		}
	}
	return m
}
