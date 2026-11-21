package ocr

import "gocv.io/x/gocv"

// This file holds utility functions to convert images (openCV mats) into number arrays that machine learning models
// can operate on.

// rgbChannelOrder maps NCHW channel index to BGR byte offset within a pixel.
var rgbChannelOrder = [3]int{2, 1, 0}

// matToDetInput converts a BGR CV8UC3 Mat to a normalized NCHW float32 tensor
// (ImageNet mean/std).
//
// It reads the Mat's backing buffer once via DataPtrUint8 and iterates in pure
// Go. The previous implementation called GetVecbAt per pixel, which crossed the
// cgo boundary (and allocated a slice) ~3·H·W times — on a 960×960 det input
// that is ~2.76M cgo calls/allocs and dominated the detection stage. The
// arithmetic order is preserved exactly so the output is bit-identical.
func matToDetInput(padded gocv.Mat) []float32 {
	h, w := padded.Rows(), padded.Cols()
	mean := [3]float32{0.485, 0.456, 0.406}
	std := [3]float32{0.229, 0.224, 0.225}

	data, err := padded.DataPtrUint8()
	if err != nil || len(data) < 3*h*w {
		return matToDetInputSlow(padded)
	}

	out := make([]float32, 3*h*w)
	for c := 0; c < 3; c++ {
		ch := rgbChannelOrder[c]
		plane := c * h * w
		for p := 0; p < h*w; p++ {
			pixel := float32(data[p*3+ch]) / 255.0
			out[plane+p] = (pixel - mean[c]) / std[c]
		}
	}
	return out
}

// matToRecInput converts a BGR CV8UC3 Mat to an NCHW float32 tensor normalized
// to [-1, 1]. Same single-buffer-read optimization as matToDetInput.
func matToRecInput(padded gocv.Mat) []float32 {
	h, w := padded.Rows(), padded.Cols()

	data, err := padded.DataPtrUint8()
	if err != nil || len(data) < 3*h*w {
		return matToRecInputSlow(padded)
	}

	out := make([]float32, 3*h*w)
	for c := 0; c < 3; c++ {
		ch := rgbChannelOrder[c]
		plane := c * h * w
		for p := 0; p < h*w; p++ {
			pixel := float32(data[p*3+ch]) / 255.0
			out[plane+p] = pixel*2.0 - 1.0
		}
	}
	return out
}

// matToDetInputSlow / matToRecInputSlow are the original per-pixel
// implementations, kept as a correctness reference and as a fallback for the
// (unexpected) case where the Mat buffer is not directly addressable, e.g. a
// non-continuous ROI. The hot path above reads the backing buffer once.
func matToDetInputSlow(padded gocv.Mat) []float32 {
	h, w := padded.Rows(), padded.Cols()
	out := make([]float32, 3*h*w)
	mean := [3]float32{0.485, 0.456, 0.406}
	std := [3]float32{0.229, 0.224, 0.225}

	idx := 0
	for c := 0; c < 3; c++ {
		ch := rgbChannelOrder[c]
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				pixel := float32(padded.GetVecbAt(y, x)[ch]) / 255.0
				out[idx] = (pixel - mean[c]) / std[c]
				idx++
			}
		}
	}
	return out
}

func matToRecInputSlow(padded gocv.Mat) []float32 {
	h, w := padded.Rows(), padded.Cols()
	out := make([]float32, 3*h*w)

	idx := 0
	for c := 0; c < 3; c++ {
		ch := rgbChannelOrder[c]
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				pixel := float32(padded.GetVecbAt(y, x)[ch]) / 255.0
				out[idx] = pixel*2.0 - 1.0
				idx++
			}
		}
	}
	return out
}
