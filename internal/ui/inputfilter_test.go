package ui

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

func TestIncompleteMouseTail(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want int
	}{
		{"plain text", "abc", 3},
		{"complete report", "\x1b[<65;41;43M", 12},
		{"cut after the button", "ab\x1b[<65", 2},
		{"cut after a separator", "\x1b[<65;41;", 0},
		{"cut before the final byte", "x\x1b[<65;41;4", 1},
		{"cut after the angle bracket", "\x1b[<", 0},
		{"complete then cut", "\x1b[<65;1;1M\x1b[<65;2;", 10},
		{"bare escape is left to Bubble Tea", "ab\x1b", 3},
		{"escape bracket is left to Bubble Tea", "ab\x1b[", 4},
		{"other escape sequence", "\x1b[A", 3},
		{"malformed report", "\x1b[<x", 4},
		{"longest held report", "\x1b[<" + strings.Repeat("1", maxHeldMouseTail-2), 0},
		{"runaway digits", "\x1b[<" + strings.Repeat("1", maxHeldMouseTail), 2 + 1 + maxHeldMouseTail},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := incompleteMouseTail([]byte(tt.in)); got != tt.want {
				t.Errorf("incompleteMouseTail(%q) = %d, want %d", tt.in, got, tt.want)
			}
		})
	}
}

func readChunks(t *testing.T, input string) [][]byte {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := w.WriteString(input); err != nil {
		t.Fatal(err)
	}
	w.Close()

	in := NewMouseSafeInput(r)
	buf := make([]byte, 256)
	var chunks [][]byte
	for {
		n, err := in.Read(buf)
		chunks = append(chunks, append([]byte(nil), buf[:n]...))
		if err == io.EOF {
			return chunks
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestMouseSafeInputNeverSplitsAReport(t *testing.T) {
	want := strings.Repeat("\x1b[<65;41;43M", 40)
	chunks := readChunks(t, want)
	for _, c := range chunks {
		if i := bytes.LastIndexByte(c, ansi.ESC); i >= 0 && !bytes.HasSuffix(c, []byte("M")) {
			t.Fatalf("read ended inside a report: %q", c[i:])
		}
	}
	if got := string(bytes.Join(chunks, nil)); got != want {
		t.Errorf("input changed: got %d bytes, want %d", len(got), len(want))
	}
}

func TestMouseSafeInputFlushesWhatIsHeldAtTheEnd(t *testing.T) {
	const want = "a\x1b[<65;4"
	if got := string(bytes.Join(readChunks(t, want), nil)); got != want {
		t.Errorf("got %q", got)
	}
}

// readInSteps writes each step to a pipe and reads once after it, returning
// what every read gave.
func readInSteps(t *testing.T, steps ...string) []string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	in := NewMouseSafeInput(r)
	buf := make([]byte, 256)
	var reads []string
	for _, step := range steps {
		if _, err := w.WriteString(step); err != nil {
			t.Fatal(err)
		}
		n, err := in.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		reads = append(reads, string(buf[:n]))
	}
	return reads
}

func TestMouseSafeInputRejoinsAReportCutAnywhere(t *testing.T) {
	const input = "ab\x1b[<65;41;43Mcd"
	for k := 1; k < len(input); k++ {
		reads := readInSteps(t, input[:k], input[k:])
		if got := strings.Join(reads, ""); got != input {
			t.Errorf("cut at %d: got %q, want %q", k, got, input)
		}
		if incompleteMouseTail([]byte(reads[0])) != len(reads[0]) {
			t.Errorf("cut at %d: first read ends inside a report: %q", k, reads[0])
		}
	}
}

func TestMouseSafeInputHoldsAReportThroughSeveralCuts(t *testing.T) {
	got := readInSteps(t, "\x1b[<6", "5;41", ";43Mxyz")
	want := []string{"", "", "\x1b[<65;41;43Mxyz"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestMouseSafeInputReleasesAHeldTailThroughASmallBuffer(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	in := NewMouseSafeInput(r)
	w.WriteString("\x1b[<65;")
	if n, _ := in.Read(make([]byte, 256)); n != 0 {
		t.Fatalf("first read returned %d bytes, want the tail held", n)
	}
	w.WriteString("1M")
	var got []byte
	buf := make([]byte, 3)
	for range 10 {
		n, err := in.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, buf[:n]...)
		if len(got) == len("\x1b[<65;1M") {
			break
		}
	}
	if string(got) != "\x1b[<65;1M" {
		t.Errorf("got %q", got)
	}
}

func TestMouseSafeInputDropsAStaleTail(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	in := NewMouseSafeInput(r)
	buf := make([]byte, 256)
	w.WriteString("\x1b[<65;1")
	if n, _ := in.Read(buf); n != 0 {
		t.Fatalf("first read returned %d bytes, want the tail held", n)
	}
	time.Sleep(heldMouseTailTTL + 20*time.Millisecond)
	w.WriteString("x")
	n, err := in.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(buf[:n]); got != "x" {
		t.Errorf("got %q, want only the new input", got)
	}
}

func TestUseTerminalStdin(t *testing.T) {
	tty, err := os.Open("/dev/tty")
	if err != nil {
		t.Skip("no controlling terminal")
	}
	defer tty.Close()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	cmd := exec.Command("true")
	useTerminalStdin(cmd, tty)
	if cmd.Stdin != tty {
		t.Errorf("Stdin = %v, want the terminal", cmd.Stdin)
	}

	cmd = exec.Command("true")
	useTerminalStdin(cmd, r)
	if cmd.Stdin != nil {
		t.Errorf("Stdin = %v, want it left for Bubble Tea when input is not a terminal", cmd.Stdin)
	}

	own := strings.NewReader("")
	cmd = exec.Command("true")
	cmd.Stdin = own
	useTerminalStdin(cmd, tty)
	if cmd.Stdin != own {
		t.Error("an explicit Stdin was replaced")
	}
}
