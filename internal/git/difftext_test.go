package git

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

func TestNormalizeDiffPairIgnoreAll(t *testing.T) {
	oldText := "func a() {\n\treturn 1\n}\n"
	newText := "func a() {\n        return 1\n}\n"
	o, n := NormalizeDiffPair(oldText, newText, WhitespaceIgnoreAll)
	if o != n {
		t.Errorf("-w reindent still differs:\nold=%q\nnew=%q", o, n)
	}
	// A real change beside a reindent survives, original text kept.
	newText2 := "func a() {\n        return 2\n}\n"
	o, n = NormalizeDiffPair(oldText, newText2, WhitespaceIgnoreAll)
	if !strings.Contains(o, "return 1") || !strings.Contains(n, "return 2") {
		t.Errorf("-w hid a real change: old=%q new=%q", o, n)
	}
}

func TestNormalizeDiffPairIgnoreBlank(t *testing.T) {
	oldText := "a\nb\n"
	newText := "a\n\n\nb\n\n"
	o, n := NormalizeDiffPair(oldText, newText, WhitespaceIgnoreBlank)
	if o != n {
		t.Errorf("-b blank lines still differ: old=%q new=%q", o, n)
	}
	// Blank-line mode does not hide whitespace inside a line.
	o, n = NormalizeDiffPair("a b\n", "a  b\n", WhitespaceIgnoreBlank)
	if o == n {
		t.Errorf("-b hid an intra-line whitespace change")
	}
}

func TestNormalizeDiffPairNoneAndEmpty(t *testing.T) {
	o, n := NormalizeDiffPair("x\n", "y\n", WhitespaceNone)
	if o != "x\n" || n != "y\n" {
		t.Errorf("none mode changed text: %q %q", o, n)
	}
	o, n = NormalizeDiffPair("", "new\n", WhitespaceIgnoreAll)
	if o != "" || n != "new\n" {
		t.Errorf("empty old: %q %q", o, n)
	}
}

func TestDetectImageGenerated(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 3, 2))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	info, ok := DetectImage(buf.Bytes())
	if !ok || info.Format != "png" || info.Width != 3 || info.Height != 2 || info.Bytes != buf.Len() {
		t.Errorf("DetectImage = %+v, %v", info, ok)
	}
	if _, ok := DetectImage([]byte("not an image")); ok {
		t.Error("text detected as image")
	}
	if !IsImagePath("a/B.PNG") || IsImagePath("a/b.go") {
		t.Error("IsImagePath wrong")
	}
}
