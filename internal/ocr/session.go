package ocr

import (
	"fmt"
	"log"

	ort "github.com/yalue/onnxruntime_go"
)

var (
	detInputCandidates  = []string{"x", "input", "images"}
	detOutputCandidates = []string{"fetch_name_0", "save_infer_model/scale_0.tmp_0", "sigmoid_0.tmp_0", "output"}
	recInputCandidates  = []string{"x", "input", "images"}
	recOutputCandidates = []string{"fetch_name_0", "save_infer_model/scale_0.tmp_0", "softmax_0.tmp_0", "output"}
)

type ortSession struct {
	session    *ort.DynamicAdvancedSession
	inputName  string
	outputName string
}

func openORTSession(modelPath string, inputCandidates, outputCandidates []string, opts *ort.SessionOptions) (*ortSession, error) {
	var lastErr error
	for _, inName := range inputCandidates {
		for _, outName := range outputCandidates {
			sess, err := ort.NewDynamicAdvancedSession(modelPath, []string{inName}, []string{outName}, opts)
			if err == nil {
				return &ortSession{
					session:    sess,
					inputName:  inName,
					outputName: outName,
				}, nil
			}
			lastErr = err
		}
	}
	return nil, fmt.Errorf("could not open ONNX session for %s: %w", modelPath, lastErr)
}

func (s *ortSession) destroy() {
	if s == nil || s.session == nil {
		return
	}
	_ = s.session.Destroy()
}

// probeDetectionBoxScale validates the detection model by running a real
// inference with an auto-allocated output, then derives the box scale (input
// size / map size) from the actual output shape. This works for both legacy
// v3 det (1/4 scale maps) and PP-OCRv5 server det (full-resolution maps)
// without relying on file-size heuristics.
func probeDetectionBoxScale(sess *ortSession) (int, error) {
	const probeH, probeW = 960, 736

	inputShape := ort.NewShape(1, 3, probeH, probeW)
	inputTensor, err := ort.NewEmptyTensor[float32](inputShape)
	if err != nil {
		return 0, fmt.Errorf("create detection probe tensor: %w", err)
	}
	defer inputTensor.Destroy()

	outputs := []ort.Value{nil}
	if err := sess.session.Run([]ort.Value{inputTensor}, outputs); err != nil {
		return 0, fmt.Errorf("probe detection run: %w", err)
	}
	out := outputs[0]
	defer out.Destroy()

	shape := out.GetShape()
	if len(shape) < 2 {
		return 0, fmt.Errorf("detection probe returned rank %d (shape %v)", len(shape), shape)
	}
	mapH := int(shape[len(shape)-2])
	if mapH <= 0 {
		return 0, fmt.Errorf("detection probe returned invalid map height (shape %v)", shape)
	}
	scale := probeH / mapH
	if scale < 1 {
		scale = 1
	}
	log.Printf("[ocr] detection probe input=%dx%d map=%v scale=%d", probeW, probeH, shape, scale)
	return scale, nil
}

func validateRecognitionShape(numClasses int, dictLen int) error {
	minClasses := dictLen + 1
	maxClasses := dictLen + 2
	if numClasses < minClasses || numClasses > maxClasses {
		return fmt.Errorf("recognition output classes=%d but dictionary has %d entries (expected %d-%d with CTC blank)", numClasses, dictLen, minClasses, maxClasses)
	}
	if numClasses != minClasses {
		log.Printf("[ocr] note: recognition classes=%d dict=%d (using CTC blank + dict indices)", numClasses, dictLen)
	}
	return nil
}

func probeRecognitionClasses(sess *ortSession) (int, error) {
	const width = 320

	inputShape := ort.NewShape(1, 3, recHeight, width)
	inputTensor, err := ort.NewEmptyTensor[float32](inputShape)
	if err != nil {
		return 0, fmt.Errorf("create probe tensor: %w", err)
	}
	defer inputTensor.Destroy()

	outputs := []ort.Value{nil}
	if err := sess.session.Run([]ort.Value{inputTensor}, outputs); err != nil {
		return 0, fmt.Errorf("probe recognition run: %w", err)
	}
	out := outputs[0]
	defer out.Destroy()

	shape := out.GetShape()
	if len(shape) != 3 {
		return 0, fmt.Errorf("unexpected recognition output rank %d (shape %v)", len(shape), shape)
	}
	classes := int(shape[2])
	log.Printf("[ocr] recognition probe shape=%v classes=%d", shape, classes)
	return classes, nil
}
