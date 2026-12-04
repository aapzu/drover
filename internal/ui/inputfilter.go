package ui

import (
	"bytes"
	"io"
	"os"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
)

const (
	maxHeldMouseTail = 32
	// heldMouseTailTTL is how long a held tail waits for its rest; a terminal
	// finishes a report within milliseconds, so an older one is stale.
	heldMouseTailTTL = 100 * time.Millisecond
)

// Bubble Tea only enters raw mode and cancels reads for a term.File.
var _ term.File = (*mouseSafeInput)(nil)

// NewMouseSafeInput wraps the terminal so that Bubble Tea never receives half
// of a mouse report.
func NewMouseSafeInput(f *os.File) io.Reader {
	return &mouseSafeInput{File: f}
}

type mouseSafeInput struct {
	*os.File
	held   []byte
	heldAt time.Time
}

func (m *mouseSafeInput) Read(p []byte) (int, error) {
	if time.Since(m.heldAt) > heldMouseTailTTL {
		m.held = m.held[:0]
	}
	n := copy(p, m.held)
	m.held = m.held[:copy(m.held, m.held[n:])]
	if len(m.held) > 0 || n == len(p) {
		return n, nil
	}
	rn, err := m.File.Read(p[n:])
	n += rn
	if err != nil {
		return n, err
	}
	cut := incompleteMouseTail(p[:n])
	m.held = append(m.held, p[cut:n]...)
	m.heldAt = time.Now()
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
		if (c < '0' || c > '9') && c != ';' {
			return len(b)
		}
	}
	return i
}
