package transcript

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// Both fixtures are hand-written in the shape of real records; no real content.
const claudeFixture = `{"type":"user","uuid":"u1","timestamp":"2026-01-01T00:00:00Z","origin":{"kind":"human"},"message":{"role":"user","content":"fix it"}}
{"type":"assistant","uuid":"a1","timestamp":"2026-01-01T00:00:01Z","cwd":"/r","message":{"model":"m1","content":[{"type":"text","text":"Let me look."}]}}
{"type":"assistant","uuid":"a2","timestamp":"2026-01-01T00:00:01Z","cwd":"/r","message":{"model":"m1","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"npm test"}}]}}
{"type":"user","uuid":"u2","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","is_error":true,"content":"Exit code 3\n\u001b[32m30 passed"}]}}
{"type":"assistant","uuid":"a3","message":{"model":"m1","content":[{"type":"tool_use","id":"t2","name":"Edit","input":{"file_path":"/r/a.go"}}]}}
{"type":"user","uuid":"u3","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t2","content":"ok"}]},"toolUseResult":{"filePath":"/r/a.go","originalFile":"a\nb\n","structuredPatch":[{"oldStart":1,"oldLines":1,"newStart":1,"newLines":2,"lines":["-a","+c","+d"]}]}}
{"type":"user","uuid":"u4","isMeta":true,"message":{"role":"user","content":"Stop hook feedback"}}
{"type":"assistant","uuid":"a4","message":{"model":"m1","content":[{"type":"text","text":"Done."}]}}
{"type":"assistant","uuid":"a4","message":{"model":"m1","content":[{"type":"text","text":"Done."}]}}
{"type":"user","uuid":"u5","origin":{"kind":"human"},"message":{"role":"user","content":"thanks"}}
{"type":"assistant","uuid":"a5","message":{"model":"m2","content":[{"type":"text","text":"Ok."}]}}
`

func TestClaude(t *testing.T) {
	s, err := ReadClaude(write(t, "s.jsonl", claudeFixture))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Turns) != 2 || s.Turns[0].Model != "m1" || s.Turns[1].Model != "m2" {
		t.Fatalf("turns: %+v", s.Turns)
	}
	if s.Automated {
		t.Errorf("automated=%v", s.Automated)
	}
	e := s.Turns[0].Events
	if len(e) != 4 {
		t.Fatalf("events: %+v", e)
	}
	if e[1].Text != "npm test" || !e[1].ExitKnown || e[1].Exit != 3 || e[1].Output != "Exit code 3\n30 passed" || e[1].Cwd != "/r" {
		t.Errorf("command: %+v", e[1])
	}
	if e[2].Before != 2 || e[2].After != 3 || e[2].Removed != "a" || e[2].Added != "c\nd" {
		t.Errorf("edit: %+v", e[2])
	}
}

const codexFixture = `{"type":"session_meta","timestamp":"2026-01-01T00:00:00Z","payload":{"id":"s","source":"exec","cwd":"/r"}}
{"type":"event_msg","payload":{"type":"task_started","turn_id":"1"}}
{"type":"turn_context","payload":{"model":"g1"}}
{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","content":[{"type":"text","text":"go"}]}}}
{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","phase":"commentary","content":[{"type":"Text","text":"I’ll look."}]}}}
{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","command":["C:\\powershell.exe","-Command","npm test"],"cwd":"file:///D:/r","aggregated_output":"no","exit_code":1,"status":"failed"}}}
{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"FileChange","status":"completed","changes":{"a.go":{"type":"add","content":"1\n2\n"}}}}}
{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"FileChange","status":"completed","changes":{"a.go":{"type":"update","unified_diff":"@@ -1,1 +1,2 @@\n-1\n+3\n+4\n"}}}}}
{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"FileChange","status":"completed","changes":{"b.go":{"type":"update","unified_diff":"@@ -1,1 +1,1 @@\n-1\n+3\n"}}}}}
`

func TestCodex(t *testing.T) {
	s, err := ReadCodex(write(t, "s.jsonl", codexFixture))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Turns) != 1 || s.Turns[0].Model != "g1" || !s.Automated || s.Turns[0].Prompt != "go" {
		t.Fatalf("%+v", s)
	}
	e := s.Turns[0].Events
	if len(e) != 5 {
		t.Fatalf("events: %+v", e)
	}
	if e[1].Text != "npm test" || !e[1].PowerShell || e[1].Exit != 1 {
		t.Errorf("command: %+v", e[1])
	}
	if e[2].Before != 0 || e[2].After != 2 || e[3].Before != 2 || e[3].After != 3 || e[4].After != -1 {
		t.Errorf("edits: %+v", e[2:])
	}
}

func TestLongSessionReadsTail(t *testing.T) {
	junk := strings.Repeat(`{"type":"user","message":{"content":"`+strings.Repeat("x", 1<<20)+`"}}`+"\n", 9)
	s, err := ReadClaude(write(t, "s.jsonl", junk+claudeFixture))
	if err != nil {
		t.Fatal(err)
	}
	if n := len(s.Turns); n == 0 || s.Turns[n-1].Model != "m2" {
		t.Errorf("last turn lost: %d turns", n)
	}
}
