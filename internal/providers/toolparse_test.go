package providers

import (
	"fmt"
	"testing"
)

func TestParseCLIToolCallsSingleAndParallelBatch(t *testing.T) {
	seq := 0
	nextID := func() string {
		seq++
		return fmt.Sprintf("call_%d", seq)
	}

	// 1. Single tool call inside markdown fence
	calls, ok := parseCLIToolCalls("```json\n{\"tool\":\"dispatch\",\"arguments\":{\"title\":\"修bug\"}}\n```", nextID)
	if !ok || len(calls) != 1 || calls[0].Function.Name != "dispatch" {
		t.Fatalf("expected 1 dispatch call, got ok=%v calls=%+v", ok, calls)
	}

	// 2. Parallel {"calls":[...]} batch
	batchJSON := `{"calls":[
		{"tool":"dispatch_to_project","arguments":{"project_id":"p1","goal":"g1"}},
		{"tool":"dispatch_to_project","arguments":{"project_id":"p2","goal":"g2"}},
		{"tool":"dispatch_to_project","arguments":{"project_id":"p3","goal":"g3"}}
	]}`
	calls, ok = parseCLIToolCalls(batchJSON, nextID)
	if !ok || len(calls) != 3 {
		t.Fatalf("expected 3 parallel calls, got ok=%v len=%d", ok, len(calls))
	}
	if calls[0].ID == calls[1].ID || calls[1].ID == calls[2].ID {
		t.Fatalf("expected unique call IDs, got %+v", calls)
	}

	// 3. Bare JSON array [...]
	arrJSON := `[{"tool":"dispatch","arguments":{"title":"A"}},{"tool":"dispatch","arguments":{"title":"B"}}]`
	calls, ok = parseCLIToolCalls(arrJSON, nextID)
	if !ok || len(calls) != 2 || calls[0].Function.Name != "dispatch" || calls[1].Function.Name != "dispatch" {
		t.Fatalf("expected 2 calls from bare array, got ok=%v calls=%+v", ok, calls)
	}
}
