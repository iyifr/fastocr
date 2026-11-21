package ocr

import "testing"

func TestSelectBestSIMCandidatePrefersRepeatedPUK(t *testing.T) {
	results := []StrategyResult{
		{
			Strategy: "raw_no_straighten",
			Lines: []string{
				"YourWelcomeBackSiMserialnumberis",
				"392340100047,3520436",
				"YourPersonalUnblockingKeyis",
				"66813863",
			},
		},
		{
			Strategy: "adaptive_thresh",
			Lines: []string{
				"YourWelcomeBackSiMserialnumberis",
				"8923,4010-0047.,3520:4363",
				"YourPersonalUnblockingKeyis",
				"56813863",
			},
		},
		{
			Strategy: "clahe_only",
			Lines: []string{
				"YourWelcomeBackSiMserialnumberis",
				"8923,4010-0047.,3520:4363",
				"YourPersonalUnblockingKeyis",
				"66813863",
			},
		},
	}

	best, ok := SelectBestSIMCandidate(results)
	if !ok {
		t.Fatal("expected a best candidate")
	}
	if best.Strategy != "clahe_only" {
		t.Fatalf("best strategy = %q, want %q", best.Strategy, "clahe_only")
	}
	result := ParseSIMResult(best.Lines)
	if result.PUK == nil || *result.PUK != "66813863" {
		t.Fatalf("puk = %v, want %q", result.PUK, "66813863")
	}
}

func TestSelectBestSIMCandidateMergesStrongerPartialPUK(t *testing.T) {
	results := []StrategyResult{
		{
			Strategy: "raw_no_straighten",
			Lines: []string{
				"YourWelcomeBackSiMserialnumberis",
				"392340100047,3520436",
				"YourPersonalUnblockingKeyis",
				"66813863",
			},
		},
		{
			Strategy: "adaptive_thresh",
			Lines: []string{
				"YourWelcomeBackSiMserialnumberis",
				"8923,4010-0047.,3520:4363",
				"YourPersonalUnblockingKeyis",
				"56813863",
			},
		},
	}

	best, ok := SelectBestSIMCandidate(results)
	if !ok {
		t.Fatal("expected a best candidate")
	}
	if best.Strategy != "merged_adaptive_thresh" {
		t.Fatalf("best strategy = %q, want %q", best.Strategy, "merged_adaptive_thresh")
	}
	result := ParseSIMResult(best.Lines)
	if result.SIMSerial == nil || *result.SIMSerial != "89234010004735204363" {
		t.Fatalf("sim = %v, want %q", result.SIMSerial, "89234010004735204363")
	}
	if result.PUK == nil || *result.PUK != "66813863" {
		t.Fatalf("puk = %v, want %q", result.PUK, "66813863")
	}
}

func TestSelectBestSIMCandidateIgnoresIncompleteResults(t *testing.T) {
	results := []StrategyResult{
		{
			Strategy: "partial",
			Lines: []string{
				"PUK: 32884350",
			},
		},
		{
			Strategy: "complete",
			Lines: []string{
				"SIM Serial: 89234010005146368580",
				"PUK: 32884350",
			},
		},
	}

	best, ok := SelectBestSIMCandidate(results)
	if !ok {
		t.Fatal("expected a best candidate")
	}
	if best.Strategy != "complete" {
		t.Fatalf("best strategy = %q, want %q", best.Strategy, "complete")
	}
}

func TestValidateSIMPrimaryFastPath(t *testing.T) {
	valid := []string{
		"SIM Serial: 89234010005146368580",
		"PUK: 32884350",
	}
	if !ValidateSIMPrimaryFastPath(valid) {
		t.Fatal("expected fast path for complete Luhn-valid SIM")
	}

	incomplete := []string{"PUK: 32884350"}
	if ValidateSIMPrimaryFastPath(incomplete) {
		t.Fatal("expected no fast path when SIM serial missing")
	}

	// Complete fields but wrong check digit — fallbacks should still run.
	invalidLuhn := []string{
		"SIM Serial: 89234010005146368581",
		"PUK: 32884350",
	}
	if ValidateSIMPrimaryFastPath(invalidLuhn) {
		t.Fatal("expected no fast path when Luhn check fails")
	}
}
