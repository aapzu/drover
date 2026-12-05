package ui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/aapzu/drover/internal/engine"
)

func benchCapture(lines int) string {
	var b strings.Builder
	for i := range lines {
		fmt.Fprintf(&b, "\x1b[32mline %d\x1b[0m some output text that fills the row\n", i)
	}
	return b.String()
}

func benchModel(b *testing.B) Model {
	b.Setenv("XDG_CONFIG_HOME", b.TempDir())
	eng, err := engine.New(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	m := testModel(200, 50, 6, 40)
	m.eng = eng
	m.previewTxt = benchCapture(20000)
	return m
}

func BenchmarkView(b *testing.B) {
	m := benchModel(b)
	b.ResetTimer()
	for range b.N {
		_ = m.View()
	}
}

func BenchmarkCaptureLines(b *testing.B) {
	txt := benchCapture(20000)
	b.ResetTimer()
	for range b.N {
		_ = captureLines(txt)
	}
}
