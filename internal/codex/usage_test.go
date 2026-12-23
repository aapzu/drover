package codex

import (
	"fmt"
	"os"
	"testing"

	"github.com/aapzu/drover/internal/agent"
)

func turnContext(model string) string {
	return fmt.Sprintf(`{"type":"turn_context","payload":{"model":%q}}`, model)
}

func tokenCount(total, last, window int) string {
	return fmt.Sprintf(`{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":%d},"last_token_usage":{"total_tokens":%d},"model_context_window":%d}}}`, total, last, window)
}

func TestScanUsage(t *testing.T) {
	path := writeRollout(t,
		turnContext("gpt-5.6-sol"),
		tokenCount(1000, 1000, 258_400),
		tokenCount(3000, 2000, 258_400),
		`{"type":"event_msg","payload":{"type":"token_count","info":null}}`,
		`{"type":"event_msg","payload":{"type":"agent_message","message":"\"token_count\" \"turn_context\""}}`)
	u := agent.Usage{Cost: 1.5}
	scan := func(offset int64, want agent.Usage) int64 {
		t.Helper()
		next, err := ScanUsage(path, offset, &u)
		if err != nil || u != want {
			t.Fatalf("usage = %+v, err %v; want %+v", u, err, want)
		}
		return next
	}
	first := agent.Usage{Model: "gpt-5.6-sol", Context: 2000, Window: 258_400, Cost: 1.5}
	offset := scan(0, first)
	if again := scan(offset, first); again != offset {
		t.Errorf("a scan with nothing new moved the offset from %d to %d", offset, again)
	}

	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(f, turnContext("gpt-6-luna"))
	fmt.Fprintln(f, tokenCount(8000, 5000, 400_000))
	f.Close()
	scan(offset, agent.Usage{Model: "gpt-6-luna", Context: 5000, Window: 400_000, Cost: 1.5})
}
