package ui

import (
	"fmt"
	"strings"
	"testing"
)

func BenchmarkCaptureLines(b *testing.B) {
	var capture strings.Builder
	for i := range 20000 {
		fmt.Fprintf(&capture, "\x1b[32mline %d\x1b[0m some output text that fills the row\n", i)
	}
	txt := capture.String()
	b.ResetTimer()
	for range b.N {
		_ = captureLines(txt)
	}
}
