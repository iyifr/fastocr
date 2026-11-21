package extract

import (
	"testing"
)

// --- SIM extraction tests ---

func TestExtractSIM_LayoutA_InlineDigits(t *testing.T) {
	lines := []string{
		"MTN START PACK",
		"SIM Serial: 8923 4010 0051 4636 8580",
		"PUK: 32884350",
		"0514636858",
		"Nigeria",
	}
	result := ExtractSIMData(lines)

	if result.SIMSerial == nil {
		t.Fatal("expected sim_serial, got nil")
	}
	if *result.SIMSerial != "89234010005146368580" {
		t.Errorf("sim_serial = %q, want %q", *result.SIMSerial, "89234010005146368580")
	}
	if result.PUK == nil {
		t.Fatal("expected puk, got nil")
	}
	if *result.PUK != "32884350" {
		t.Errorf("puk = %q, want %q", *result.PUK, "32884350")
	}
}

func TestExtractSIM_LayoutA_DigitsSpreadAcrossLines(t *testing.T) {
	lines := []string{
		"SIM Serial:",
		"8923 4010",
		"0051 4636 8580",
		"PUK: 32884350",
	}
	result := ExtractSIMData(lines)

	if result.SIMSerial == nil {
		t.Fatal("expected sim_serial, got nil")
	}
	if *result.SIMSerial != "89234010005146368580" {
		t.Errorf("sim_serial = %q, want %q", *result.SIMSerial, "89234010005146368580")
	}
	if result.PUK == nil {
		t.Fatal("expected puk, got nil")
	}
	if *result.PUK != "32884350" {
		t.Errorf("puk = %q, want %q", *result.PUK, "32884350")
	}
}

func TestExtractSIM_LayoutB_StackedLabels(t *testing.T) {
	// Layout B: first 8 SIM digits, then 8 PUK digits, then 12 more SIM digits.
	lines := []string{
		"SIM Serial:",
		"PUK:",
		"89234010",
		"32884350",
		"005146368580",
	}
	result := ExtractSIMData(lines)

	if result.SIMSerial == nil {
		t.Fatal("expected sim_serial, got nil")
	}
	if *result.SIMSerial != "89234010005146368580" {
		t.Errorf("sim_serial = %q, want %q", *result.SIMSerial, "89234010005146368580")
	}
	if result.PUK == nil {
		t.Fatal("expected puk, got nil")
	}
	if *result.PUK != "32884350" {
		t.Errorf("puk = %q, want %q", *result.PUK, "32884350")
	}
}

func TestExtractSIM_LayoutB_FullSerialOnOneLine(t *testing.T) {
	lines := []string{
		"SIM Serial:",
		"PUK:",
		"89234010005146368580",
		"32884350",
	}
	result := ExtractSIMData(lines)

	if result.SIMSerial == nil {
		t.Fatal("expected sim_serial, got nil")
	}
	if *result.SIMSerial != "89234010005146368580" {
		t.Errorf("sim_serial = %q, want %q", *result.SIMSerial, "89234010005146368580")
	}
	if result.PUK == nil {
		t.Fatal("expected puk, got nil")
	}
	if *result.PUK != "32884350" {
		t.Errorf("puk = %q, want %q", *result.PUK, "32884350")
	}
}

func TestExtractSIM_DifferentCard(t *testing.T) {
	lines := []string{
		"MTN SIM Card",
		"To begin, scan the QR code below",
		"SIM Serial: 8923 4010 0056 5014 7875",
		"PUK: 62996513",
		"0565014787",
	}
	result := ExtractSIMData(lines)

	if result.SIMSerial == nil {
		t.Fatal("expected sim_serial, got nil")
	}
	if *result.SIMSerial != "89234010005650147875" {
		t.Errorf("sim_serial = %q, want %q", *result.SIMSerial, "89234010005650147875")
	}
	if result.PUK == nil {
		t.Fatal("expected puk, got nil")
	}
	if *result.PUK != "62996513" {
		t.Errorf("puk = %q, want %q", *result.PUK, "62996513")
	}
}

func TestExtractSIM_NoKeywords(t *testing.T) {
	lines := []string{
		"MTN START PACK",
		"Some random text",
		"No useful data here",
	}
	result := ExtractSIMData(lines)

	if result.SIMSerial != nil {
		t.Errorf("expected nil sim_serial, got %q", *result.SIMSerial)
	}
	if result.PUK != nil {
		t.Errorf("expected nil puk, got %q", *result.PUK)
	}
}

func TestExtractSIM_EmptyInput(t *testing.T) {
	result := ExtractSIMData(nil)
	if result.SIMSerial != nil || result.PUK != nil {
		t.Error("expected nil results for empty input")
	}
}

func TestExtractSIM_IsComplete(t *testing.T) {
	lines := []string{
		"SIM Serial: 89234010005146368580",
		"PUK: 32884350",
	}
	result := ExtractSIMData(lines)
	if !result.IsComplete() {
		t.Error("expected complete SIM result")
	}
}

func TestExtractSIM_IsIncomplete(t *testing.T) {
	lines := []string{
		"SIM Serial: 89234010005146368580",
	}
	result := ExtractSIMData(lines)
	if result.IsComplete() {
		t.Error("expected incomplete SIM result (missing PUK)")
	}
}

func TestExtractSIM_PUKKeywordRunTogether(t *testing.T) {
	lines := []string{
		"YourWelcomeBackSiMserialnumberis",
		"9234010004735204364 PersonalUnblockingKeyis",
		"66813863",
	}
	result := ExtractSIMData(lines)

	if result.PUK == nil {
		t.Fatal("expected puk, got nil")
	}
	if *result.PUK != "66813863" {
		t.Errorf("puk = %q, want %q", *result.PUK, "66813863")
	}
	if result.SIMSerial == nil {
		t.Fatal("expected sim_serial, got nil")
	}
	if *result.SIMSerial != "89234010004735204364" {
		t.Errorf("sim_serial = %q, want %q", *result.SIMSerial, "89234010004735204364")
	}
}

func TestExtractSIM_Leading8Recovery(t *testing.T) {
	lines := []string{
		"9234010004234823901 PersonalUnblocingK 98565353",
	}
	result := ExtractSIMData(lines)

	if result.PUK == nil {
		t.Fatal("expected puk, got nil")
	}
	if *result.PUK != "98565353" {
		t.Errorf("puk = %q, want %q", *result.PUK, "98565353")
	}
	if result.SIMSerial == nil {
		t.Fatal("expected sim_serial, got nil")
	}
	if *result.SIMSerial != "89234010004234823901" {
		t.Errorf("sim_serial = %q, want %q", *result.SIMSerial, "89234010004234823901")
	}
}

func TestExtractSIM_FallbackWithoutSIMKeyword(t *testing.T) {
	lines := []string{
		"PUK: 32884350",
		"9234010005146368580",
	}
	result := ExtractSIMData(lines)

	if result.PUK == nil {
		t.Fatal("expected puk, got nil")
	}
	if *result.PUK != "32884350" {
		t.Errorf("puk = %q, want %q", *result.PUK, "32884350")
	}
	if result.SIMSerial == nil {
		t.Fatal("expected sim_serial from fallback, got nil")
	}
	if *result.SIMSerial != "89234010005146368580" {
		t.Errorf("sim_serial = %q, want %q", *result.SIMSerial, "89234010005146368580")
	}
}

func TestExtractSIM_PUKLookaheadSkipsSerialPrefix(t *testing.T) {
	lines := []string{
		"SIM PUK 3288435",
		"89234010",
		"0038",
		"51463685",
		"Nigeria",
	}
	result := ExtractSIMData(lines)

	if result.PUK == nil {
		t.Fatal("expected puk, got nil")
	}
	if *result.PUK != "32884350" {
		t.Errorf("puk = %q, want %q", *result.PUK, "32884350")
	}
	if result.SIMSerial == nil {
		t.Fatal("expected sim_serial, got nil")
	}
	if *result.SIMSerial != "89234010003851463685" {
		t.Errorf("sim_serial = %q, want %q", *result.SIMSerial, "89234010003851463685")
	}
}

func TestFixMTNSerial(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"9234010005146368580", "89234010005146368580"},
		{"89234010005146368580", "89234010005146368580"},
		{"39234010004735204363", "89234010004735204363"},
	}
	for _, tt := range tests {
		got := fixMTNSerial(tt.input)
		if got != tt.want {
			t.Errorf("fixMTNSerial(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

// --- IMEI extraction tests ---

func TestExtractIMEI_Standard(t *testing.T) {
	lines := []string{
		"Model: ZLT",
		"IMEI:863030060111070",
		"MAC:98A942B5333B",
		"S/N:X25MAX863030060111070",
	}
	result := ExtractIMEI(lines)

	if result.IMEI == nil {
		t.Fatal("expected imei, got nil")
	}
	if *result.IMEI != "863030060111070" {
		t.Errorf("imei = %q, want %q", *result.IMEI, "863030060111070")
	}
}

func TestExtractIMEI_SpaceSeparated(t *testing.T) {
	lines := []string{
		"IMEI: 86303006 0111070",
	}
	result := ExtractIMEI(lines)

	if result.IMEI == nil {
		t.Fatal("expected imei, got nil")
	}
	if *result.IMEI != "863030060111070" {
		t.Errorf("imei = %q, want %q", *result.IMEI, "863030060111070")
	}
}

func TestExtractIMEI_NextLine(t *testing.T) {
	lines := []string{
		"IMEI:",
		"863030060111070",
	}
	result := ExtractIMEI(lines)

	if result.IMEI == nil {
		t.Fatal("expected imei, got nil")
	}
	if *result.IMEI != "863030060111070" {
		t.Errorf("imei = %q, want %q", *result.IMEI, "863030060111070")
	}
}

func TestExtractIMEI_IMEVariant(t *testing.T) {
	lines := []string{
		"IME1: 863030060111070",
	}
	result := ExtractIMEI(lines)

	if result.IMEI == nil {
		t.Fatal("expected imei, got nil")
	}
	if *result.IMEI != "863030060111070" {
		t.Errorf("imei = %q, want %q", *result.IMEI, "863030060111070")
	}
}

func TestExtractIMEI_MEIVariant(t *testing.T) {
	lines := []string{
		"MEI:860232055508301",
	}
	result := ExtractIMEI(lines)

	if result.IMEI == nil {
		t.Fatal("expected imei, got nil")
	}
	if *result.IMEI != "860232055508301" {
		t.Errorf("imei = %q, want %q", *result.IMEI, "860232055508301")
	}
}

func TestExtractIMEI_NoIMEI(t *testing.T) {
	lines := []string{
		"Model: ZLT",
		"MAC:98A942B5333B",
		"S/N:X25MAX863030060111070",
	}
	result := ExtractIMEI(lines)

	if result.IMEI != nil {
		t.Errorf("expected nil imei, got %q", *result.IMEI)
	}
}

func TestExtractIMEI_IsComplete(t *testing.T) {
	lines := []string{"IMEI:863030060111070"}
	result := ExtractIMEI(lines)
	if !result.IsComplete() {
		t.Error("expected complete Mifi result")
	}
}

func TestExtractIMEI_IsIncomplete(t *testing.T) {
	lines := []string{"No IMEI here"}
	result := ExtractIMEI(lines)
	if result.IsComplete() {
		t.Error("expected incomplete Mifi result")
	}
}

// --- helper tests ---

func TestExtractDigits(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"8923 4010 0051 4636 8580", "89234010005146368580"},
		{"PUK: 32884350", "32884350"},
		{"IMEI:863030060111070", "863030060111070"},
		{"no digits here", ""},
		{"", ""},
	}
	for _, tt := range tests {
		got := ExtractDigits(tt.input)
		if got != tt.want {
			t.Errorf("ExtractDigits(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}
