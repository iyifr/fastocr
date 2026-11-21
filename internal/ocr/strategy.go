package ocr

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/iyifr/fastocr/internal/extract"
	"gocv.io/x/gocv"
)

// MaxProcessingSec is the hard deadline for the entire OCR phase.
var MaxProcessingSec = 10.0

// StrategyResult holds the output of a single strategy attempt.
type StrategyResult struct {
	Strategy string
	Lines    []string
	Err      error
}

type simParsedResult struct {
	result StrategyResult
	parsed extract.SIMResult
}

// Validator decides whether OCR lines constitute a complete result.
// Returns true if the result is good enough to stop trying.
type Validator func(lines []string) bool

// CandidateSelector chooses the best strategy output after multiple attempts.
type CandidateSelector func(results []StrategyResult) (StrategyResult, bool)

// RunStrategies executes the fan-out OCR pipeline:
//  1. Run primary strategy synchronously.
//  2. If primary yields a complete result (or SIM fast path: complete + Luhn-valid), return immediately.
//  3. Otherwise, fan-out all fallback strategies as goroutines.
//  4. Return the first complete result, cancelling the rest.
//  5. If no complete result, return the best partial.
func RunStrategies(ctx context.Context, lease engineLease, img gocv.Mat, validate Validator, selectBest CandidateSelector, primaryFastPath Validator) ([]string, string) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(MaxProcessingSec*float64(time.Second)))
	defer cancel()

	pctx := BuildPreprocessContext(img)
	defer pctx.Close()

	// --- Primary strategy (synchronous) ---
	primary := PrimaryVariant(pctx)
	defer primary.Image.Close()

	log.Printf("trying primary strategy: %s", primary.Name)
	lines, err := detectAndRecognize(ctx, lease, primary.Image, false)
	if err != nil {
		log.Printf("primary strategy %s failed: %v", primary.Name, err)
	}
	log.Printf("strategy '%s' raw lines: %v", primary.Name, lines)
	attempts := []StrategyResult{{Strategy: primary.Name, Lines: lines, Err: err}}
	if selectBest == nil && err == nil && validate(lines) {
		log.Printf("complete result from primary strategy '%s'", primary.Name)
		return lines, primary.Name
	}
	if primaryFastPath != nil && err == nil && primaryFastPath(lines) {
		log.Printf("complete Luhn-valid result from primary strategy '%s' — skipping fallbacks", primary.Name)
		return lines, primary.Name
	}

	bestLines := lines
	bestStrategy := primary.Name

	// Check if the image is already upright (skip 180° variants).
	skipRotations := !shouldTryRotations(lines)

	// --- Fan-out fallback strategies ---
	fallbacks := FallbackVariants(pctx)

	// Filter out rotated variants if image looks upright.
	if skipRotations {
		var filtered []StrategyImage
		for _, fb := range fallbacks {
			if strings.HasSuffix(fb.Name, "_180") {
				fb.Image.Close()
				continue
			}
			filtered = append(filtered, fb)
		}
		fallbacks = filtered
		log.Printf("skipping 180° variants; %d fallbacks remaining", len(fallbacks))
	}

	if len(fallbacks) == 0 {
		if selectBest != nil {
			if best, ok := selectBest(attempts); ok {
				return best.Lines, best.Strategy
			}
		}
		return bestLines, bestStrategy
	}

	log.Printf("fan-out %d fallback strategies (throttled by engine budget)", len(fallbacks))

	// Buffered to len(fallbacks) so a goroutine can always send and exit even
	// after the collector returns early — no goroutine leak.
	results := make(chan StrategyResult, len(fallbacks))

	for _, fb := range fallbacks {
		go func(si StrategyImage) {
			defer si.Image.Close()

			// Cheap bail-out before queueing for an engine: an earlier strategy
			// may have already produced a complete result and cancelled ctx.
			if ctx.Err() != nil {
				results <- StrategyResult{Strategy: si.Name, Err: ctx.Err()}
				return
			}

			// detectAndRecognize borrows an engine from the shared budget, so
			// concurrent fan-out is bounded by the pool size — no separate
			// strategy-worker semaphore needed.
			log.Printf("  trying strategy: %s", si.Name)
			lines, err := detectAndRecognize(ctx, lease, si.Image, false)
			results <- StrategyResult{
				Strategy: si.Name,
				Lines:    lines,
				Err:      err,
			}
		}(fb)
	}

	// Collect results — return on first complete result.
	remaining := len(fallbacks)
	for remaining > 0 {
		select {
		case <-ctx.Done():
			log.Printf("OCR budget exhausted (%v)", ctx.Err())
			if selectBest != nil {
				if best, ok := selectBest(attempts); ok {
					log.Printf("returning best scored result from '%s' after OCR budget exhausted", best.Strategy)
					return best.Lines, best.Strategy
				}
			}
			return bestLines, bestStrategy

		case r := <-results:
			remaining--
			if r.Err != nil {
				log.Printf("  strategy '%s' failed: %v", r.Strategy, r.Err)
				continue
			}
			attempts = append(attempts, r)
			if selectBest == nil && validate(r.Lines) {
				log.Printf("complete result from strategy '%s' — cancelling others", r.Strategy)
				cancel() // cancel remaining goroutines
				return r.Lines, r.Strategy
			}
			// Track best partial.
			if len(r.Lines) > len(bestLines) {
				bestLines = r.Lines
				bestStrategy = r.Strategy
			}
		}
	}

	if selectBest != nil {
		if best, ok := selectBest(attempts); ok {
			log.Printf("returning best scored result from '%s'", best.Strategy)
			return best.Lines, best.Strategy
		}
	}

	log.Printf("no complete result; returning best from '%s'", bestStrategy)
	return bestLines, bestStrategy
}

// shouldTryRotations checks if the OCR output indicates the image is already upright.
func shouldTryRotations(lines []string) bool {
	readableLines := 0
	alphaChars := 0
	for _, line := range lines {
		alphaCount := 0
		for _, ch := range line {
			if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') {
				alphaCount++
			}
		}
		alphaChars += alphaCount
		if alphaCount >= 8 {
			readableLines++
		}
	}
	return !(readableLines >= 4 && alphaChars >= 80)
}

// OCRResult is the final structured result of the OCR pipeline.
type OCRResult struct {
	SIMSerial *string `json:"sim_serial,omitempty"`
	PUK       *string `json:"puk,omitempty"`
	IMEI      *string `json:"imei,omitempty"`
	ContentOK bool    `json:"content_ok"`
	Error     string  `json:"error,omitempty"`
}

// ValidateSIMLines returns true if OCR lines yield a complete SIM result.
func ValidateSIMLines(lines []string) bool {
	return extract.ExtractSIMData(lines).IsComplete()
}

// ValidateSIMPrimaryFastPath returns true when the primary strategy produced a
// complete SIM result with a Luhn-valid serial, so fallback fan-out can be skipped.
func ValidateSIMPrimaryFastPath(lines []string) bool {
	parsed := extract.ExtractSIMData(lines)
	if !parsed.IsComplete() || parsed.SIMSerial == nil {
		return false
	}
	return extract.IsLuhnValid(*parsed.SIMSerial)
}

// ValidateMifiLines returns true if OCR lines yield a complete Mifi result.
func ValidateMifiLines(lines []string) bool {
	return extract.ExtractIMEI(lines).IsComplete()
}

// SelectBestSIMCandidate scores complete SIM candidates across OCR strategies.
func SelectBestSIMCandidate(results []StrategyResult) (StrategyResult, bool) {
	serialCounts := map[string]int{}
	pukCounts := map[string]int{}
	var parsedResults []simParsedResult
	for _, result := range results {
		if result.Err != nil {
			continue
		}
		parsed := extract.ExtractSIMData(result.Lines)
		parsedResults = append(parsedResults, simParsedResult{result: result, parsed: parsed})
		if parsed.SIMSerial != nil {
			serialCounts[*parsed.SIMSerial]++
		}
		if parsed.PUK != nil {
			pukCounts[*parsed.PUK]++
		}
	}

	var best StrategyResult
	var bestParsed extract.SIMResult
	bestScore := -1
	bestLuhn := false
	for _, item := range parsedResults {
		result := item.result
		parsed := item.parsed
		if !parsed.IsComplete() {
			continue
		}
		score := scoreSIMCandidate(result.Lines, parsed, serialCounts, pukCounts)
		luhn := extract.IsLuhnValid(*parsed.SIMSerial)
		log.Printf("candidate strategy=%s score=%d luhn=%v sim=%s puk=%s", result.Strategy, score, luhn, *parsed.SIMSerial, *parsed.PUK)
		// Luhn-valid ICCIDs rank above any Luhn-invalid candidate regardless of
		// frequency; within the same Luhn tier the heuristic score decides.
		if bestScore < 0 || (luhn && !bestLuhn) || (luhn == bestLuhn && score > bestScore) {
			best = result
			bestParsed = parsed
			bestScore = score
			bestLuhn = luhn
		}
	}
	if bestScore < 0 {
		return best, false
	}

	if bestParsed.SIMSerial != nil && bestParsed.PUK != nil {
		bestPUK, bestPUKScore := selectBestPUK(parsedResults, pukCounts)
		currentPUKScore := scorePUKField(best.Strategy, best.Lines, *bestParsed.PUK, pukCounts)
		if bestPUK != "" && bestPUK != *bestParsed.PUK && bestPUKScore > currentPUKScore+10 {
			log.Printf(
				"merged SIM candidate: strategy=%s sim=%s puk=%s (replaced %s, field_score %d>%d)",
				best.Strategy,
				*bestParsed.SIMSerial,
				bestPUK,
				*bestParsed.PUK,
				bestPUKScore,
				currentPUKScore,
			)
			return StrategyResult{
				Strategy: "merged_" + best.Strategy,
				Lines: []string{
					"SIM Serial: " + *bestParsed.SIMSerial,
					"PUK: " + bestPUK,
				},
			}, true
		}
	}
	return best, bestScore >= 0
}

func scoreSIMCandidate(lines []string, parsed extract.SIMResult, serialCounts, pukCounts map[string]int) int {
	if parsed.SIMSerial == nil || parsed.PUK == nil {
		return -1
	}

	score := 100
	score += 30 * serialCounts[*parsed.SIMSerial]
	score += 40 * pukCounts[*parsed.PUK]
	score += 25 * countDigitEvidence(lines, *parsed.SIMSerial)
	score += 35 * countPUKKeywordEvidence(lines, *parsed.PUK)

	// Prefer unrotated/non-destructive OCR text when evidence otherwise ties.
	if hasReadableWelcomeText(lines) {
		score += 10
	}
	return score
}

func countDigitEvidence(lines []string, value string) int {
	count := 0
	for _, line := range lines {
		digits := extract.ExtractDigits(line)
		if strings.Contains(digits, value) {
			count++
			continue
		}
		if len(value) == 20 && strings.HasPrefix(value, "8") && strings.Contains(digits, value[1:]) {
			count++
		}
	}
	return count
}

func countPUKKeywordEvidence(lines []string, puk string) int {
	count := 0
	for i, line := range lines {
		if !containsPUKKeyword(line) {
			continue
		}
		if strings.Contains(extract.ExtractDigits(line), puk) {
			count++
			continue
		}
		if i+1 < len(lines) && strings.Contains(extract.ExtractDigits(lines[i+1]), puk) {
			count++
		}
	}
	return count
}

func selectBestPUK(results []simParsedResult, pukCounts map[string]int) (string, int) {
	bestPUK := ""
	bestScore := -1
	for _, item := range results {
		if item.parsed.PUK == nil {
			continue
		}
		puk := *item.parsed.PUK
		score := scorePUKField(item.result.Strategy, item.result.Lines, puk, pukCounts)
		if score > bestScore {
			bestPUK = puk
			bestScore = score
		}
	}
	return bestPUK, bestScore
}

func scorePUKField(strategy string, lines []string, puk string, pukCounts map[string]int) int {
	score := 10 * pukCounts[puk]
	score += 50 * countPUKKeywordEvidence(lines, puk)
	if strategy == "raw_no_straighten" {
		score += 20
	}
	if len(puk) == 8 {
		score += 5
	}
	return score
}

func containsPUKKeyword(line string) bool {
	upper := strings.ToUpper(line)
	return strings.Contains(upper, "PUK") ||
		strings.Contains(upper, "PERSONALUNBLOCKING") ||
		strings.Contains(upper, "PERSONAL UNBLOCKING") ||
		strings.Contains(upper, "UNBLOCKINGKEY") ||
		strings.Contains(upper, "UNBLOCKING KEY") ||
		strings.Contains(upper, "UNBLOCINGK")
}

func hasReadableWelcomeText(lines []string) bool {
	for _, line := range lines {
		upper := strings.ToUpper(line)
		if strings.Contains(upper, "WELCOME") || strings.Contains(upper, "SIM") {
			return true
		}
	}
	return false
}

// ParseSIMResult converts OCR lines into a structured SIM response.
func ParseSIMResult(lines []string) OCRResult {
	r := extract.ExtractSIMData(lines)
	return OCRResult{
		SIMSerial: r.SIMSerial,
		PUK:       r.PUK,
		ContentOK: r.IsComplete(),
	}
}

// ParseMifiResult converts OCR lines into a structured Mifi response.
func ParseMifiResult(lines []string) OCRResult {
	r := extract.ExtractIMEI(lines)
	return OCRResult{
		IMEI:      r.IMEI,
		ContentOK: r.IsComplete(),
	}
}

// setupRequestType returns the parse function, validator, candidate selector,
// and primary fast-path for a given request type.
func setupRequestType(requestType string) (func([]string) OCRResult, Validator, CandidateSelector, Validator, error) {
	switch requestType {
	case "SIM":
		return ParseSIMResult, ValidateSIMLines, SelectBestSIMCandidate, ValidateSIMPrimaryFastPath, nil
	case "Mifi":
		return ParseMifiResult, ValidateMifiLines, nil, nil, nil
	default:
		return nil, nil, nil, nil, fmt.Errorf("unsupported type: %s", requestType)
	}
}

// processDecoded runs the OCR pipeline on an already-decoded image, borrowing
// engines from the shared budget per inference (see engineLease).
func processDecoded(ctx context.Context, lease engineLease, img gocv.Mat, requestType string) OCRResult {
	parseResult, validator, selector, primaryFastPath, err := setupRequestType(requestType)
	if err != nil {
		return OCRResult{Error: err.Error()}
	}

	lines, strategy := RunStrategies(ctx, lease, img, validator, selector, primaryFastPath)
	result := parseResult(lines)

	log.Printf("strategy=%s content_ok=%v type=%s", strategy, result.ContentOK, requestType)
	return result
}
