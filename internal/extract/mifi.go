package extract

import (
	"regexp"
	"strings"
)

// MifiResult holds parsed Mifi device data.
type MifiResult struct {
	IMEI *string
}

// IsComplete returns true if the IMEI was found.
func (r MifiResult) IsComplete() bool {
	return r.IMEI != nil
}

// imeiKeywordRe matches IMEI/IME/IME1/ME1/MEI keywords and captures everything after.
// ME1 is included because OCR sometimes drops the leading "I" from "IME1".
// MEI is included because OCR sometimes drops the leading "I" from "IMEI".
var imeiKeywordRe = regexp.MustCompile(`(?i)(IMEI|IME1?|ME[I1])[\s:]*(.*)`)

// ExtractIMEI parses OCR text lines to extract a 15-digit IMEI.
// Looks for "IMEI", "IME", "IME1", "ME1", or "MEI" keywords and accumulates digits
// from the text AFTER the keyword to avoid capturing digits in the keyword itself.
func ExtractIMEI(data []string) MifiResult {
	for i := range data {
		upper := strings.ToUpper(data[i])
		if !strings.Contains(upper, "IMEI") && !strings.Contains(upper, "IME") && !strings.Contains(upper, "ME1") && !strings.Contains(upper, "MEI") {
			continue
		}

		// Extract digits only from text after the keyword.
		afterKeyword := data[i]
		if m := imeiKeywordRe.FindStringSubmatch(data[i]); m != nil {
			afterKeyword = m[2] // text after "IMEI:" / "IME1:" etc.
		}

		lineDigits := ExtractDigits(afterKeyword)
		if len(lineDigits) >= 15 {
			s := lineDigits[:15]
			return MifiResult{IMEI: &s}
		}
		digitsAccum := lineDigits
		for j := i + 1; j < len(data); j++ {
			digitsAccum += ExtractDigits(data[j])
			if len(digitsAccum) >= 15 {
				s := digitsAccum[:15]
				return MifiResult{IMEI: &s}
			}
		}
		break
	}
	return MifiResult{}
}
