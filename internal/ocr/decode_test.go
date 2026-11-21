package ocr

import "testing"

func oneHot(seq []int, numClasses int) []float32 {
	data := make([]float32, len(seq)*numClasses)
	for t, c := range seq {
		data[t*numClasses+c] = 1
	}
	return data
}

func TestCTCGreedyDecode_SpaceClass(t *testing.T) {
	dict := []string{"a", "b"}
	numClasses := len(dict) + 2
	space := len(dict) + 1
	data := oneHot([]int{1, 0, space, 2}, numClasses)

	if got, _, _ := ctcGreedyDecode(data, 4, numClasses, dict, true); got != "a b" {
		t.Fatalf("document mode: got %q, want %q", got, "a b")
	}
	if got, _, _ := ctcGreedyDecode(data, 4, numClasses, dict, false); got != "ab" {
		t.Fatalf("SIM mode: got %q, want %q", got, "ab")
	}
}
