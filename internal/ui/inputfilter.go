package ui

import (
	"bytes"
	"io"
	"os"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
)

const maxHeldMouseTail = 32

// Bubble Tea only enters raw mode and cancels reads for a term.File.
var _ term.File = (*mouseSafeInput)(nil)

// NewMouseSafeInput wraps the terminal so that Bubble Tea never receives half
// of a mouse report.
func NewMouseSafeInput(f *os.File) io.Reader {
	return &mouseSafeInput{File: f}
}

type mouseSafeInput struct {
	*os.File
	held []byte
}

// Read drops a held tail that the next bytes cannot finish.
func (m *mouseSafeInput) Read(p []byte) (int, error) {
	whole := len(m.held) > 0 && m.held[0] == ansi.ESC
	n := copy(p, m.held)
	m.held = m.held[:copy(m.held, m.held[n:])]
	if len(m.held) > 0 || n == len(p) {
		return n, nil
	}
	rn, err := m.File.Read(p[n:])
	if whole && !continuesMouseReport(p[n:n+rn]) {
		n = copy(p, p[n:n+rn])
	} else {
		n += rn
	}
	if err != nil {
		return n, err
	}
	cut := incompleteMouseTail(p[:n])
	m.held = append(m.held, p[cut:n]...)
	return cut, nil
}

// incompleteMouseTail returns where a trailing, unfinished SGR mouse report
// (ESC [ < b ; x ; y M) begins in b, or len(b) if there is none.
func incompleteMouseTail(b []byte) int {
	i := bytes.LastIndexByte(b, ansi.ESC)
	if i < 0 {
		return len(b)
	}
	rest := b[i+1:]
	if len(rest) < 2 || rest[0] != '[' || rest[1] != '<' || len(rest) > maxHeldMouseTail {
		return len(b)
	}
	for _, c := range rest[2:] {
		if !isMouseParam(c) {
			return len(b)
		}
	}
	return i
}

// continuesMouseReport reports whether b can be the rest of a held report:
// parameters, then the final byte or the end of b.
func continuesMouseReport(b []byte) bool {
	for _, c := range b[:min(len(b), maxHeldMouseTail+1)] {
		if c == 'M' || c == 'm' {
			return true
		}
		if !isMouseParam(c) {
			return false
		}
	}
	return len(b) <= maxHeldMouseTail
}

func isMouseParam(c byte) bool {
	return c >= '0' && c <= '9' || c == ';'
}
