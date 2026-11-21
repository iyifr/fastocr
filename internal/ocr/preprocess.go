package ocr

import (
	"image"
	"image/color"
	"math"

	"gocv.io/x/gocv"
)

const (
	maxDimension             = 1000
	minDimension             = 800
	smallImageLongSideThresh = 400
	smallImageMinDim         = 1000
)

// Strategy names matching the Python implementation.
const (
	StrategyRawNoStraighten   = "raw_no_straighten"
	StrategyOriginal          = "original"
	StrategyCLAHEOnly         = "clahe_only"
	StrategyAdaptiveThresh    = "adaptive_thresh"
	StrategyOriginal180       = "original_180"
	StrategyCLAHE180          = "clahe_180"
	StrategyAdaptiveThresh180 = "adaptive_thresh_180"
)

// PreprocessContext holds shared images for all strategies.
type PreprocessContext struct {
	RawNoStraighten gocv.Mat // original resized, no straightening
	BaseImage       gocv.Mat // resized + possibly straightened SIM card
}

// StrategyImage pairs a strategy name with its preprocessed image.
type StrategyImage struct {
	Name  string
	Image gocv.Mat
}

// ResizeToMaxDimension resizes an image keeping aspect ratio.
// Upscales if too small, downscales if too large.
func ResizeToMaxDimension(img gocv.Mat) gocv.Mat {
	h, w := img.Rows(), img.Cols()
	longSide := max(w, h)

	effectiveMin := minDimension
	if longSide < smallImageLongSideThresh {
		effectiveMin = smallImageMinDim
	}

	var scale float64
	if longSide < effectiveMin {
		scale = float64(effectiveMin) / float64(longSide)
	} else if longSide > maxDimension {
		scale = float64(maxDimension) / float64(longSide)
	} else {
		result := gocv.NewMat()
		img.CopyTo(&result)
		return result
	}

	newW := int(float64(w) * scale)
	newH := int(float64(h) * scale)
	result := gocv.NewMat()
	gocv.Resize(img, &result, image.Point{X: newW, Y: newH}, 0, 0, gocv.InterpolationLanczos4)
	return result
}

// DetectAndStraightenSIMCard detects a yellow SIM card and applies perspective correction.
// Returns the straightened image or an empty Mat if detection fails.
func DetectAndStraightenSIMCard(img gocv.Mat) gocv.Mat {
	hsv := gocv.NewMat()
	defer hsv.Close()
	gocv.CvtColor(img, &hsv, gocv.ColorBGRToHSV)

	// Yellow color range for MTN SIM cards.
	lowerYellow := gocv.NewScalar(15, 30, 30, 0)
	upperYellow := gocv.NewScalar(40, 255, 255, 0)

	mask := gocv.NewMat()
	defer mask.Close()
	gocv.InRangeWithScalar(hsv, lowerYellow, upperYellow, &mask)

	// Morphological cleanup.
	kernel := gocv.GetStructuringElement(gocv.MorphRect, image.Point{X: 5, Y: 5})
	defer kernel.Close()

	closed := gocv.NewMat()
	defer closed.Close()
	gocv.MorphologyEx(mask, &closed, gocv.MorphClose, kernel)

	opened := gocv.NewMat()
	defer opened.Close()
	gocv.MorphologyEx(closed, &opened, gocv.MorphOpen, kernel)

	contours := gocv.FindContours(opened, gocv.RetrievalExternal, gocv.ChainApproxSimple)
	defer contours.Close()

	if contours.Size() == 0 {
		return gocv.NewMat()
	}

	// Find largest contour.
	maxArea := 0.0
	maxIdx := -1
	for i := 0; i < contours.Size(); i++ {
		area := gocv.ContourArea(contours.At(i))
		if area > maxArea {
			maxArea = area
			maxIdx = i
		}
	}

	imgArea := float64(img.Rows() * img.Cols())
	if maxArea < imgArea*0.05 {
		return gocv.NewMat()
	}

	// Approximate contour to polygon.
	largest := contours.At(maxIdx)
	peri := gocv.ArcLength(largest, true)
	approx := gocv.ApproxPolyDP(largest, 0.02*peri, true)
	defer approx.Close()

	if approx.Size() != 4 {
		return gocv.NewMat()
	}

	// Extract the 4 corner points and order them.
	pts := make([]image.Point, 4)
	for i := 0; i < 4; i++ {
		pts[i] = approx.At(i)
	}
	ordered := orderPoints(pts)

	widthA := dist(ordered[0], ordered[1])
	widthB := dist(ordered[2], ordered[3])
	maxWidth := int(math.Max(widthA, widthB))

	heightA := dist(ordered[0], ordered[3])
	heightB := dist(ordered[1], ordered[2])
	maxHeight := int(math.Max(heightA, heightB))

	if maxWidth < 10 || maxHeight < 10 {
		return gocv.NewMat()
	}

	src := gocv.NewPointVectorFromPoints(ordered)
	defer src.Close()

	dst := []image.Point{
		{X: 0, Y: 0},
		{X: maxWidth - 1, Y: 0},
		{X: maxWidth - 1, Y: maxHeight - 1},
		{X: 0, Y: maxHeight - 1},
	}

	srcMat := pointsToMat(ordered)
	defer srcMat.Close()
	dstMat := pointsToMat(dst)
	defer dstMat.Close()

	M := gocv.GetPerspectiveTransform2f(srcMat, dstMat)
	defer M.Close()

	result := gocv.NewMat()
	gocv.WarpPerspective(img, &result, M, image.Point{X: maxWidth, Y: maxHeight})
	return result
}

// BuildPreprocessContext prepares shared state for all OCR strategies.
func BuildPreprocessContext(img gocv.Mat) PreprocessContext {
	resized := ResizeToMaxDimension(img)

	rawCopy := gocv.NewMat()
	resized.CopyTo(&rawCopy)

	straightened := DetectAndStraightenSIMCard(resized)
	base := resized
	if !straightened.Empty() {
		base.Close()
		base = straightened
	} else {
		straightened.Close()
	}

	return PreprocessContext{
		RawNoStraighten: rawCopy,
		BaseImage:       base,
	}
}

// PrimaryVariant returns the least destructive variant for first-pass OCR.
func PrimaryVariant(ctx PreprocessContext) StrategyImage {
	copy := gocv.NewMat()
	ctx.RawNoStraighten.CopyTo(&copy)
	return StrategyImage{Name: StrategyRawNoStraighten, Image: copy}
}

// FallbackVariants generates all fallback preprocessing variants.
func FallbackVariants(ctx PreprocessContext) []StrategyImage {
	var variants []StrategyImage

	// Original (resized, possibly straightened).
	orig := gocv.NewMat()
	ctx.BaseImage.CopyTo(&orig)
	variants = append(variants, StrategyImage{Name: StrategyOriginal, Image: orig})

	// CLAHE only.
	gray := gocv.NewMat()
	defer gray.Close()
	gocv.CvtColor(ctx.BaseImage, &gray, gocv.ColorBGRToGray)

	clahe := gocv.NewCLAHEWithParams(2.0, image.Point{X: 8, Y: 8})
	defer clahe.Close()

	enhanced := gocv.NewMat()
	clahe.Apply(gray, &enhanced)

	claheRGB := gocv.NewMat()
	gocv.CvtColor(enhanced, &claheRGB, gocv.ColorGrayToBGR)
	variants = append(variants, StrategyImage{Name: StrategyCLAHEOnly, Image: claheRGB})

	// Adaptive threshold.
	thresh := gocv.NewMat()
	gocv.AdaptiveThreshold(enhanced, &thresh, 255,
		gocv.AdaptiveThresholdGaussian, gocv.ThresholdBinary, 15, 10)
	enhanced.Close()

	threshRGB := gocv.NewMat()
	gocv.CvtColor(thresh, &threshRGB, gocv.ColorGrayToBGR)
	thresh.Close()
	variants = append(variants, StrategyImage{Name: StrategyAdaptiveThresh, Image: threshRGB})

	// 180-degree rotated variants.
	rotBase := gocv.NewMat()
	gocv.Rotate(ctx.BaseImage, &rotBase, gocv.Rotate180Clockwise)
	variants = append(variants, StrategyImage{Name: StrategyOriginal180, Image: rotBase})

	grayR := gocv.NewMat()
	defer grayR.Close()
	rotCopy := gocv.NewMat()
	rotBase.CopyTo(&rotCopy)
	gocv.CvtColor(rotCopy, &grayR, gocv.ColorBGRToGray)
	rotCopy.Close()

	enhancedR := gocv.NewMat()
	clahe.Apply(grayR, &enhancedR)

	claheR := gocv.NewMat()
	gocv.CvtColor(enhancedR, &claheR, gocv.ColorGrayToBGR)
	variants = append(variants, StrategyImage{Name: StrategyCLAHE180, Image: claheR})

	threshR := gocv.NewMat()
	gocv.AdaptiveThreshold(enhancedR, &threshR, 255,
		gocv.AdaptiveThresholdGaussian, gocv.ThresholdBinary, 15, 10)
	enhancedR.Close()

	threshRR := gocv.NewMat()
	gocv.CvtColor(threshR, &threshRR, gocv.ColorGrayToBGR)
	threshR.Close()
	variants = append(variants, StrategyImage{Name: StrategyAdaptiveThresh180, Image: threshRR})

	return variants
}

// Close frees the Mats in a PreprocessContext.
func (ctx *PreprocessContext) Close() {
	ctx.RawNoStraighten.Close()
	ctx.BaseImage.Close()
}

// --- geometry helpers ---

func orderPoints(pts []image.Point) []image.Point {
	ordered := make([]image.Point, 4)
	// Sum = x+y: smallest → top-left, largest → bottom-right.
	// Diff = y-x: smallest → top-right, largest → bottom-left.
	sums := make([]int, 4)
	diffs := make([]int, 4)
	for i, p := range pts {
		sums[i] = p.X + p.Y
		diffs[i] = p.Y - p.X
	}
	ordered[0] = pts[argmin(sums)]  // top-left
	ordered[2] = pts[argmax(sums)]  // bottom-right
	ordered[1] = pts[argmin(diffs)] // top-right
	ordered[3] = pts[argmax(diffs)] // bottom-left
	return ordered
}

func dist(a, b image.Point) float64 {
	dx := float64(a.X - b.X)
	dy := float64(a.Y - b.Y)
	return math.Sqrt(dx*dx + dy*dy)
}

func argmin(s []int) int {
	idx := 0
	for i, v := range s {
		if v < s[idx] {
			idx = i
		}
		_ = v
	}
	return idx
}

func argmax(s []int) int {
	idx := 0
	for i, v := range s {
		if v > s[idx] {
			idx = i
		}
		_ = v
	}
	return idx
}

func pointsToMat(pts []image.Point) gocv.Point2fVector {
	points := make([]gocv.Point2f, len(pts))
	for i, p := range pts {
		points[i] = gocv.Point2f{X: float32(p.X), Y: float32(p.Y)}
	}
	return gocv.NewPoint2fVectorFromPoints(points)
}

// --- image quality assessment ---

// QualityResult contains image quality signals.
type QualityResult struct {
	QualityOK    bool              `json:"quality_ok"`
	QualityScore int               `json:"quality_score"`
	Issues       []string          `json:"issues"`
	ImageSize    ImageSize         `json:"image_size"`
	Signals      map[string]Signal `json:"signals"`
}

type ImageSize struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

type Signal struct {
	Value float64 `json:"value"`
	OK    bool    `json:"ok"`
}

const resolutionMinPx = 100_000

func AssessQuality(img gocv.Mat) QualityResult {
	h, w := img.Rows(), img.Cols()
	totalPx := h * w

	gray := gocv.NewMat()
	defer gray.Close()
	gocv.CvtColor(img, &gray, gocv.ColorBGRToGray)

	// Sharpness: Laplacian variance.
	lap := gocv.NewMat()
	defer lap.Close()
	gocv.Laplacian(gray, &lap, gocv.MatTypeCV64F, 1, 1, 0, gocv.BorderDefault)
	meanLap, stdLap := gocv.NewMat(), gocv.NewMat()
	defer meanLap.Close()
	defer stdLap.Close()
	gocv.MeanStdDev(lap, &meanLap, &stdLap)
	sharpness := stdLap.GetDoubleAt(0, 0) * stdLap.GetDoubleAt(0, 0)

	// Contrast: std of grayscale.
	meanG, stdG := gocv.NewMat(), gocv.NewMat()
	defer meanG.Close()
	defer stdG.Close()
	gocv.MeanStdDev(gray, &meanG, &stdG)
	contrast := stdG.GetDoubleAt(0, 0)
	brightness := meanG.GetDoubleAt(0, 0)

	// Glare + underexposure.
	glareFrac := 0.0
	underexpFrac := 0.0
	data, _ := gray.DataPtrUint8()
	for _, v := range data {
		if v > 240 {
			glareFrac++
		}
		if v < 15 {
			underexpFrac++
		}
	}
	pixCount := float64(len(data))
	if pixCount > 0 {
		glareFrac /= pixCount
		underexpFrac /= pixCount
	}

	signals := map[string]Signal{
		"sharpness":              {Value: sharpness, OK: sharpness >= 60.0},
		"contrast":               {Value: contrast, OK: contrast >= 25.0},
		"brightness":             {Value: brightness, OK: brightness >= 40.0 && brightness <= 225.0},
		"glare_fraction":         {Value: glareFrac, OK: glareFrac <= 0.12},
		"underexposure_fraction": {Value: underexpFrac, OK: underexpFrac <= 0.20},
		"resolution_px":          {Value: float64(totalPx), OK: totalPx >= resolutionMinPx},
	}

	score := 0
	var issues []string
	for name, sig := range signals {
		if sig.OK {
			score++
		} else {
			issues = append(issues, name)
		}
	}

	return QualityResult{
		QualityOK:    len(issues) == 0,
		QualityScore: score,
		Issues:       issues,
		ImageSize:    ImageSize{Width: w, Height: h},
		Signals:      signals,
	}
}

// IsLowResolution returns true if the image is below the resolution threshold
// AND has other quality issues — matching Python's rejection logic.
func IsLowResolution(q QualityResult) bool {
	resSig, ok := q.Signals["resolution_px"]
	return ok && !resSig.OK && !q.QualityOK
}

// Unused color constant to avoid import errors.
var _ = color.Black
