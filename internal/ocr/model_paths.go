package ocr

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	ModelSetAuto    = "auto"
	ModelSetPPOCRv5 = "ppocrv5"
	ModelSetPPOCRv4 = "ppocrv4"
	// ModelSetHybrid pairs the lightweight legacy v3 detector (flat det.onnx)
	// with the PP-OCRv5 recognizer + dictionary. This is the best accuracy /
	// latency trade-off: v5 server det is accurate but slow on CPU, while v3
	// det produces good boxes far faster once DB post-processing is correct.
	ModelSetHybrid = "hybrid"
)

// resolvedModels holds absolute paths to ONNX assets.
type resolvedModels struct {
	DetPath  string
	RecPath  string
	DictPath string
	Set      string
}

func resolveModelPaths(cfg EngineConfig) (resolvedModels, error) {
	base := cfg.ModelsDir
	if base == "" {
		base = "./models"
	}

	set := cfg.ModelSet
	if set == "" {
		set = ModelSetAuto
	}

	var det, rec, dict string

	if cfg.DetModel != "" {
		det = cfg.DetModel
	} else {
		switch set {
		case ModelSetPPOCRv5:
			det = filepath.Join(base, "ppocrv5", "det.onnx")
		case ModelSetPPOCRv4:
			det = filepath.Join(base, "ppocrv4", "det.onnx")
		case ModelSetHybrid:
			det = firstExisting(
				filepath.Join(base, "det.onnx"),
				filepath.Join(base, "ppocrv4", "det.onnx"),
			)
		case ModelSetAuto:
			det = firstExisting(
				filepath.Join(base, "det.onnx"),
				filepath.Join(base, "ppocrv5", "det.onnx"),
				filepath.Join(base, "ppocrv4", "det.onnx"),
			)
		default:
			return resolvedModels{}, fmt.Errorf("unknown model set %q", set)
		}
	}

	if cfg.RecModel != "" {
		rec = cfg.RecModel
	} else {
		switch set {
		case ModelSetPPOCRv5, ModelSetHybrid:
			rec = firstExisting(
				filepath.Join(base, "ppocrv5", "rec.onnx"),
				filepath.Join(base, "rec.onnx"),
			)
		case ModelSetPPOCRv4:
			rec = filepath.Join(base, "ppocrv4", "rec.onnx")
		case ModelSetAuto:
			rec = firstExisting(
				filepath.Join(base, "ppocrv5", "rec.onnx"),
				filepath.Join(base, "rec.onnx"),
				filepath.Join(base, "ppocrv4", "rec.onnx"),
			)
		default:
			return resolvedModels{}, fmt.Errorf("unknown model set %q", set)
		}
	}

	if cfg.DictPath != "" {
		dict = cfg.DictPath
	} else {
		switch set {
		case ModelSetPPOCRv5, ModelSetHybrid:
			dict = firstExisting(
				filepath.Join(base, "ppocrv5", "dict.txt"),
				filepath.Join(base, "en_dict.txt"),
			)
		case ModelSetPPOCRv4:
			dict = filepath.Join(base, "ppocrv4", "en_dict.txt")
		case ModelSetAuto:
			dict = firstExisting(
				filepath.Join(base, "ppocrv5", "dict.txt"),
				filepath.Join(base, "en_dict.txt"),
				filepath.Join(base, "ppocrv4", "en_dict.txt"),
			)
		default:
			return resolvedModels{}, fmt.Errorf("unknown model set %q", set)
		}
	}

	if det == "" || rec == "" || dict == "" {
		return resolvedModels{}, fmt.Errorf("could not resolve OCR model paths under %s (set=%s)", base, set)
	}

	for label, p := range map[string]string{"detection": det, "recognition": rec, "dictionary": dict} {
		if _, err := os.Stat(p); err != nil {
			return resolvedModels{}, fmt.Errorf("%s model missing: %s (%w)", label, p, err)
		}
	}

	resolvedSet := set
	if set == ModelSetAuto {
		switch {
		case containsPath(rec, "ppocrv5") && !containsPath(det, "ppocrv5"):
			resolvedSet = "hybrid"
		case containsPath(det, "ppocrv5") || containsPath(rec, "ppocrv5"):
			resolvedSet = ModelSetPPOCRv5
		case containsPath(det, "ppocrv4") || containsPath(rec, "ppocrv4"):
			resolvedSet = ModelSetPPOCRv4
		default:
			resolvedSet = "legacy"
		}
	}

	return resolvedModels{
		DetPath:  det,
		RecPath:  rec,
		DictPath: dict,
		Set:      resolvedSet,
	}, nil
}

func firstExisting(paths ...string) string {
	for _, p := range paths {
		if p == "" {
			continue
		}
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func containsPath(path, segment string) bool {
	return strings.Contains(filepath.ToSlash(path), "/"+segment+"/")
}
