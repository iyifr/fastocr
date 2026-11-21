package extract

import (
	"log"
	"regexp"
	"strings"
	"unicode"
)

// SIMResult holds parsed SIM card data.
type SIMResult struct {
	SIMSerial *string
	PUK       *string
}

// IsComplete returns true if both fields are populated.
func (r SIMResult) IsComplete() bool {
	return r.SIMSerial != nil &&
		r.PUK != nil &&
		isValidMTNSerial(*r.SIMSerial) &&
		len(*r.PUK) == 8
}

// ExtractSIMData parses OCR text lines to extract SIM serial (20 digits) and PUK (8 digits).
//
// Handles two MTN SIM card layouts:
//
//	Layout A (inline): "SIM Serial: 8923 4010 0051 4636 8580" / "PUK: 32884350"
//	Layout B (stacked): labels adjacent with no digits, digit blocks below.
func ExtractSIMData(data []string) SIMResult {
	result := SIMResult{}

	pukIdx := findPUKLineIndex(data)
	simIdx := findSIMLineIndex(data)

	log.Printf("extract_sim: %d lines, sim_line=%v, puk_line=%v", len(data), simIdx, pukIdx)

	// Detect stacked layout (Layout B): labels adjacent, neither has digits.
	stackedLayout := false
	if simIdx != nil && pukIdx != nil {
		simDigits := ExtractDigits(data[*simIdx])
		pukDigits := ExtractDigits(data[*pukIdx])
		first := min(*simIdx, *pukIdx)
		second := max(*simIdx, *pukIdx)
		labelsClose := (second - first) <= 2
		neitherHasDigits := len(simDigits) == 0 && len(pukDigits) == 0

		digitsBetween := false
		for k := first + 1; k < second; k++ {
			if len(ExtractDigits(data[k])) > 0 {
				digitsBetween = true
				break
			}
		}
		if labelsClose && neitherHasDigits && !digitsBetween {
			stackedLayout = true
		}
	}

	if stackedLayout {
		startLine := max(*simIdx, *pukIdx) + 1
		var digitChunks []string
		allDigits := ""
		for j := startLine; j < len(data); j++ {
			lineDigits := ExtractDigits(data[j])
			if lineDigits != "" {
				digitChunks = append(digitChunks, lineDigits)
			}
			allDigits += lineDigits
		}

		digitsAbove := ""
		for j := 0; j < min(*simIdx, *pukIdx); j++ {
			digitsAbove += ExtractDigits(data[j])
		}

		if len(digitChunks) > 0 && len(digitChunks[0]) >= 20 {
			s := digitChunks[0][:20]
			result.SIMSerial = &s
			if len(digitChunks) > 1 && len(digitChunks[1]) >= 8 {
				p := digitChunks[1][:8]
				result.PUK = &p
			}
		} else if len(allDigits) >= 28 {
			s := allDigits[:8] + allDigits[16:28]
			result.SIMSerial = &s
			p := allDigits[8:16]
			result.PUK = &p
		} else if len(allDigits) >= 16 {
			p := allDigits[8:16]
			result.PUK = &p
			simPart1 := allDigits[:8]
			simPart2 := allDigits[16:]
			combined := simPart1 + simPart2
			if len(combined) >= 20 {
				s := combined[:20]
				result.SIMSerial = &s
			}
		} else if len(allDigits) >= 8 {
			p := allDigits[:8]
			result.PUK = &p
			if len(digitsAbove) >= 20 {
				s := digitsAbove[:20]
				result.SIMSerial = &s
			}
		}
	} else {
		// Layout A: labels with inline or adjacent digits.

		// Extract PUK first — digits after the keyword, then subsequent lines.
		if pukIdx != nil {
			pukDigits := extractDigitsAfterPUKKeyword(data[*pukIdx])
			lookahead := min(*pukIdx+4, len(data))
			for j := *pukIdx + 1; j < lookahead; j++ {
				if len(pukDigits) >= 8 {
					break
				}
				lineDigits := ExtractDigits(data[j])
				if looksLikeMTNSerialDigits(lineDigits) {
					continue
				}
				pukDigits += lineDigits
			}
			if len(pukDigits) >= 8 {
				p := pukDigits[:8]
				result.PUK = &p
			} else if len(pukDigits) >= 4 {
				result.PUK = &pukDigits
			}
		}

		if simIdx != nil {
			stopBefore := len(data)
			if pukIdx != nil && *pukIdx > *simIdx {
				stopBefore = *pukIdx
			}
			digitsAccum := ""
			for j := *simIdx; j < stopBefore; j++ {
				digitsAccum += ExtractDigits(data[j])
				if s := tryExtractSIMSerial(digitsAccum); s != nil {
					result.SIMSerial = s
					break
				}
			}
			// Digits on the PUK line often belong to the SIM serial (before the keyword).
			if result.SIMSerial == nil && pukIdx != nil && *pukIdx > *simIdx {
				digitsAccum += extractDigitsBeforePUKKeyword(data[*pukIdx])
				if s := tryExtractSIMSerial(digitsAccum); s != nil {
					result.SIMSerial = s
				}
			}
			// If not enough digits before PUK, also accumulate from lines after PUK.
			// On MTN SIM cards the last ~10 digits of the serial often appear below the PUK.
			if result.SIMSerial == nil && pukIdx != nil && *pukIdx > *simIdx {
				pukDigitLen := 0
				if result.PUK != nil {
					pukDigitLen = len(*result.PUK)
				}
				afterPUK := *pukIdx + 1
				for j := afterPUK; j < len(data); j++ {
					lineDigits := ExtractDigits(data[j])
					// Skip lines that look like the PUK value itself.
					if pukDigitLen > 0 && lineDigits == *result.PUK {
						continue
					}
					digitsAccum += lineDigits
					if s := tryExtractSIMSerial(digitsAccum); s != nil {
						result.SIMSerial = s
						break
					}
				}
			}
			if result.SIMSerial == nil {
				digitsAbove := ""
				for j := 0; j < *simIdx; j++ {
					digitsAbove += ExtractDigits(data[j])
				}
				combined := digitsAbove + digitsAccum
				if s := tryExtractSIMSerial(combined); s != nil {
					result.SIMSerial = s
				}
			}
		}
	}

	// Fix common MTN serial OCR errors.
	if result.SIMSerial != nil {
		fixed := fixMTNSerial(*result.SIMSerial)
		result.SIMSerial = &fixed
	}

	// Fallback: if no SIM keyword was found but PUK was, try to assemble
	// 20 SIM digits from all lines excluding the PUK value.
	if result.SIMSerial == nil && pukIdx != nil {
		var allDigits string
		for j, line := range data {
			var lineDigits string
			if j == *pukIdx {
				// Keep SIM digits before the keyword; drop PUK digits after it.
				lineDigits = extractDigitsBeforePUKKeyword(line)
			} else {
				lineDigits = ExtractDigits(line)
				if result.PUK != nil && lineDigits == *result.PUK {
					continue
				}
			}
			allDigits += lineDigits
		}
		if len(allDigits) >= 19 {
			if s := tryExtractSIMSerial(allDigits); s != nil {
				result.SIMSerial = s
			}
		}
	}

	return result
}

// fixMTNSerial corrects common OCR errors in MTN SIM serial numbers.
// MTN serials always start with 8923401000. OCR frequently drops the leading 8.
func fixMTNSerial(serial string) string {
	if len(serial) == 19 && strings.HasPrefix(serial, "923401000") {
		return "8" + serial
	}
	if len(serial) >= 20 {
		// If a stray digit replaced the leading 8.
		idx := strings.Index(serial, "923401000")
		if idx == 1 && serial[0] != '8' {
			return "8" + serial[1:]
		}
	}
	return serial
}

func isValidMTNSerial(serial string) bool {
	return len(serial) == 20 && strings.HasPrefix(serial, "8923401000")
}

// IsLuhnValid reports whether an all-digit string passes the Luhn checksum.
// MTN SIM serials (ICCIDs) carry a Luhn check digit, so this is a reliable way
// to break ties between OCR candidates that differ by a misread digit.
func IsLuhnValid(digits string) bool {
	if len(digits) == 0 {
		return false
	}
	sum := 0
	double := false
	for i := len(digits) - 1; i >= 0; i-- {
		c := digits[i]
		if c < '0' || c > '9' {
			return false
		}
		d := int(c - '0')
		if double {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		double = !double
	}
	return sum%10 == 0
}

func looksLikeMTNSerialDigits(digits string) bool {
	return strings.HasPrefix(digits, "89234010") ||
		strings.HasPrefix(digits, "8923401000") ||
		strings.HasPrefix(digits, "9234010") ||
		strings.HasPrefix(digits, "923401000")
}

// tryExtractSIMSerial returns a 20-digit serial if enough digits are present,
// applying MTN leading-8 recovery for 19-digit candidates.
func tryExtractSIMSerial(digits string) *string {
	if idx := strings.Index(digits, "8923401000"); idx >= 0 && len(digits[idx:]) >= 20 {
		s := digits[idx : idx+20]
		return &s
	}
	if idx := strings.Index(digits, "923401000"); idx >= 0 && len(digits[idx:]) >= 19 {
		fixed := fixMTNSerial(digits[idx : idx+19])
		if isValidMTNSerial(fixed) {
			return &fixed
		}
	}
	if len(digits) >= 20 {
		fixed := fixMTNSerial(digits[:20])
		if isValidMTNSerial(fixed) {
			return &fixed
		}
	}
	if len(digits) >= 19 {
		fixed := fixMTNSerial(digits[:19])
		if isValidMTNSerial(fixed) {
			return &fixed
		}
	}
	return nil
}

// --- helpers ---

// pukKeywordPatterns lists PUK-related keywords longest-first for greedy matching.
var pukKeywordPatterns = []string{
	"PERSONALUNBLOCKINGKEY",
	"PERSONAL UNBLOCKING KEY",
	"PERSONALUNBLOCKING",
	"UNBLOCKINGKEY",
	"UNBLOCKING KEY",
	"UNBLOCINGK",
	"UNBLOCKINCK",
	"PUK",
}

// pukLineRe matches PUK/PU/PIK followed by optional separator and digits.
// OCR sometimes reads "PUK" as "PU", "PIK", or "PUH".
var pukLineRe = regexp.MustCompile(`(?i)(PUK|PU[^A-Z]|PIK|PUH|SUK)[\s:]*\d`)

func findLoosePUKKeyword(upper string) (int, int) {
	bestStart := -1
	bestEnd := -1
	for _, kw := range []string{"PIK", "PUH", "SUK"} {
		if idx := strings.Index(upper, kw); idx >= 0 && (bestStart < 0 || idx < bestStart) {
			bestStart = idx
			bestEnd = idx + len(kw)
		}
	}
	for start := 0; start < len(upper); {
		idx := strings.Index(upper[start:], "PU")
		if idx < 0 {
			break
		}
		idx += start
		if idx+2 >= len(upper) || !isASCIIUpper(upper[idx+2]) {
			if bestStart < 0 || idx < bestStart {
				bestStart = idx
				bestEnd = idx + 2
			}
			break
		}
		start = idx + 1
	}
	return bestStart, bestEnd
}

func isASCIIUpper(b byte) bool {
	return b >= 'A' && b <= 'Z'
}

func findPUKKeywordStart(upper string) int {
	best := -1
	for _, kw := range pukKeywordPatterns {
		if idx := strings.Index(upper, kw); idx >= 0 && (best < 0 || idx < best) {
			best = idx
		}
	}
	if start, _ := findLoosePUKKeyword(upper); start >= 0 && (best < 0 || start < best) {
		best = start
	}
	return best
}

func findPUKKeywordEnd(upper string) int {
	best := -1
	for _, kw := range pukKeywordPatterns {
		if idx := strings.Index(upper, kw); idx >= 0 {
			end := idx + len(kw)
			if end > best {
				best = end
			}
		}
	}
	if _, end := findLoosePUKKeyword(upper); end > best {
		best = end
	}
	return best
}

func extractDigitsAfterPUKKeyword(line string) string {
	upper := strings.ToUpper(line)
	if end := findPUKKeywordEnd(upper); end >= 0 {
		return ExtractDigits(line[end:])
	}
	return ExtractDigits(line)
}

func extractDigitsBeforePUKKeyword(line string) string {
	upper := strings.ToUpper(line)
	if idx := findPUKKeywordStart(upper); idx >= 0 {
		return ExtractDigits(line[:idx])
	}
	return ExtractDigits(line)
}

func findPUKLineIndex(data []string) *int {
	for i, line := range data {
		upper := strings.ToUpper(line)
		if strings.Contains(upper, "PUK") ||
			strings.Contains(upper, "PERSONAL UNBLOCKING") ||
			strings.Contains(upper, "UNBLOCKING KEY") ||
			strings.Contains(upper, "PERSONALUNBLOCKING") ||
			strings.Contains(upper, "UNBLOCKINGKEY") ||
			strings.Contains(upper, "UNBLOCINGK") ||
			strings.Contains(upper, "UNBLOCKINCK") {
			return &i
		}
	}
	// Fuzzy fallback: "PU" followed by digits (OCR may drop the K).
	for i, line := range data {
		if pukLineRe.MatchString(line) {
			return &i
		}
	}
	return nil
}

var simSerialRe = regexp.MustCompile(`(?i)SIM\s*[:\-]?\s*SERIAL|SERIAL\s*NUMBER|SIMSerial`)

func findSIMLineIndex(data []string) *int {
	for i, line := range data {
		if simSerialRe.MatchString(line) {
			return &i
		}
	}
	for i, line := range data {
		upper := strings.ToUpper(line)
		if !strings.Contains(upper, "SIM") {
			continue
		}
		if len(ExtractDigits(line)) >= 4 {
			return &i
		}
		if i+1 < len(data) && len(ExtractDigits(data[i+1])) >= 4 {
			return &i
		}
	}
	return nil
}

// ExtractDigits returns only the digit characters from a string.
func ExtractDigits(text string) string {
	var b strings.Builder
	for _, r := range text {
		if unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}
