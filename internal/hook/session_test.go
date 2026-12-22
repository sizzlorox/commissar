package hook

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sizzlorox/commissar/internal/transcript"
)

func TestStart(t *testing.T) {
	h := t.TempDir()
	c := Config{CLI: "claude", Home: h}
	out, err := Start(c, strings.NewReader(`{"hook_event_name":"SubagentStart","agent_type":"Explore"}`))
	if err != nil {
		t.Fatal(err)
	}
	var o struct {
		H struct{ HookEventName, AdditionalContext string } `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(out, &o); err != nil {
		t.Fatal(err)
	}
	if o.H.HookEventName != "SubagentStart" || !strings.Contains(o.H.AdditionalContext, "# The Constitution") {
		t.Errorf("%s", out)
	}
	if n := len([]rune(o.H.AdditionalContext)); n > 10_000 {
		t.Errorf("%d characters; Claude cuts off at 10,000", n)
	}
	put(t, filepath.Join(h, ".commissar", "mode"), "off")
	if out, _ := Start(c, strings.NewReader(`{"hook_event_name":"SessionStart"}`)); !strings.Contains(string(out), "paused") || strings.Contains(string(out), "Constitution") {
		t.Errorf("a paused session should say so and add nothing else: %s", out)
	}
}

const badTurn = `{"type":"user","uuid":"1","origin":{"kind":"human"},"message":{"content":"fix"}}
{"type":"assistant","uuid":"2","message":{"content":[{"type":"text","text":"Let me fix it."}]}}
{"type":"assistant","uuid":"3","message":{"content":[{"type":"tool_use","id":"t","name":"Edit","input":{"file_path":"/r/a.go"}}]}}
{"type":"user","uuid":"4","message":{"content":[{"type":"tool_result","tool_use_id":"t","content":"ok"}]},"toolUseResult":{"filePath":"/r/a.go","originalFile":"a\n","structuredPatch":[{"lines":["-a","+if vendor == birch"]}]}}
`

// review runs one Stop hook over badTurn with a stand-in for the reviewer.
func review(t *testing.T, h string, again bool, answer string, fail error) (out string, asked int) {
	t.Helper()
	p := filepath.Join(h, "t.jsonl")
	put(t, p, badTurn)
	in, _ := json.Marshal(map[string]any{"session_id": "s", "hook_event_name": "Stop", "transcript_path": p, "last_assistant_message": "Fixed.", "stop_hook_active": again})
	c := Config{CLI: "claude", Home: h, Ask: func(_ context.Context, _, _, prompt string) (string, error) {
		asked++
		if !strings.Contains(prompt, "Avoid god files") || !strings.Contains(prompt, "if vendor == birch") {
			t.Error("the reviewer needs the whole constitution and the turn")
		}
		return answer, fail
	}}
	b, err := Review(c, strings.NewReader(string(in)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b), asked
}

const found = `Sure: {"breaches":[
{"principle":"Build abstract, reusable pieces","quote":"if vendor == birch","fix":"Use a table."},
{"principle":"Build abstract, reusable pieces","quote":"this text is not in the turn","fix":"INVENTED QUOTE"},
{"principle":"Always use tabs","quote":"if vendor == birch","fix":"INVENTED PRINCIPLE"}]}`

func TestReviewSendsBackOnce(t *testing.T) {
	h := t.TempDir()
	out, _ := review(t, h, false, found, nil)
	for _, want := range []string{`"decision":"block"`, "Use a table."} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in %s", want, out)
		}
	}
	if strings.Contains(out, "Verification:") {
		t.Errorf("the reviewer decides about verification when it answers: %s", out)
	}
	if strings.Contains(out, "INVENTED") {
		t.Errorf("a made-up finding got through: %s", out)
	}
	if out, asked := review(t, h, true, found, nil); out != "" || asked != 0 {
		t.Errorf("a second round: %s", out)
	}
}

func TestReviewModes(t *testing.T) {
	h := t.TempDir()
	put(t, filepath.Join(h, ".commissar", "mode"), "log")
	if out, asked := review(t, h, false, found, nil); out != "" || asked != 0 {
		t.Errorf("log mode must not interrupt or ask: %s", out)
	}
	got, err := Stats(h)
	if err != nil || got["narration violation"] != 1 || got["verification violation"] != 1 {
		t.Errorf("%v %v", got, err)
	}
}

func TestReviewerFailure(t *testing.T) {
	out, _ := review(t, t.TempDir(), false, "", errors.New("offline"))
	if !strings.Contains(out, "Verification:") {
		t.Errorf("the built-in check must survive a failed reviewer: %s", out)
	}
}

func TestReviewerRetries(t *testing.T) {
	calls := 0
	c := Config{Ask: func(context.Context, string, string, string) (string, error) {
		if calls++; calls == 1 {
			return "", errors.New("hung")
		}
		return `{"breaches":[]}`, nil
	}}
	if _, err := c.judgeTurn("rules", "", transcript.Turn{}); err != nil || calls != 2 {
		t.Errorf("%v after %d calls", err, calls)
	}
}

func TestGrownBigFile(t *testing.T) {
	for _, c := range []struct {
		name, file, command string
		lines, add          int
		want                bool
	}{
		{"script", "big.go", "python - <<'E'\ns=open('big.go').read()\nE", 500, 20, true},
		{"redirect", "big.go", "cat x >> ./big.go", 500, 20, true},
		{"small change", "big.go", "sed -i s/a/b/ big.go", 500, 5, false},
		{"small file", "small.go", "cat x >> small.go", 50, 20, false},
		{"not code", "big.md", "cat x >> big.md", 500, 20, false},
		{"only read", "big.go", "cat big.go", 500, 0, false},
	} {
		h := t.TempDir()
		p := filepath.Join(h, c.file)
		put(t, p, strings.Repeat("x\n", c.lines))
		conf := Config{CLI: "claude", Home: h}
		in, _ := json.Marshal(map[string]any{"session_id": "s", "cwd": h, "tool_name": "Bash", "tool_input": map[string]string{"command": c.command}})
		conf.Run(in)
		put(t, p, strings.Repeat("x\n", c.lines+c.add))
		conf.Run(in) // a later call must not replace the first size
		if got := conf.grown("s"); (len(got) > 0) != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
		if got := conf.grown("s"); got != nil {
			t.Errorf("%s: notes should be gone: %v", c.name, got)
		}
	}
}

// Run is a shorthand for a hook call with JSON input.
func (c Config) Run(in []byte) []byte { return Run(c, strings.NewReader(string(in))) }

func TestReminders(t *testing.T) {
	h := t.TempDir()
	big, small, tr := filepath.Join(h, "big.go"), filepath.Join(h, "small.go"), filepath.Join(h, "t.jsonl")
	put(t, big, strings.Repeat("x\n", 500))
	put(t, small, "x\n")
	put(t, tr, badTurn)
	call := func(file, transcript string) string {
		in, _ := json.Marshal(map[string]any{"session_id": "s", "tool_name": "Edit", "transcript_path": transcript,
			"tool_input": map[string]string{"file_path": file, "old_string": "x", "new_string": "a\nb\nc\nd\ne"}})
		return string(Run(Config{CLI: "claude", Home: h}, strings.NewReader(string(in))))
	}
	if out := call(small, ""); out != "" {
		t.Errorf("small file: %s", out)
	}
	if out := call(big, tr); !strings.Contains(out, "god files") || !strings.Contains(out, "No narration") || strings.Contains(out, "permissionDecision") {
		t.Errorf("want two notes and no decision: %s", out)
	}
	if out := call(big, tr); out != "" {
		t.Errorf("reminded twice: %s", out)
	}
}

func TestStartAlways(t *testing.T) {
	h := t.TempDir()
	put(t, filepath.Join(h, "rules.md"), "# Mine\n")
	put(t, filepath.Join(h, ".commissar", "config.json"), `{"constitution":"~/rules.md"}`)
	put(t, filepath.Join(h, ".claude", "CLAUDE.md"), "@~/rules.md\n")
	start := func() string {
		b, err := Start(Config{CLI: "claude", Home: h}, strings.NewReader(`{"hook_event_name":"SessionStart"}`))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if start() != "" {
		t.Error("already imported, so nothing to add")
	}
	t.Setenv("COMMISSAR_START", "always")
	if !strings.Contains(start(), "# Mine") {
		t.Error("always must hand it over")
	}
}

func TestCompactionResetsReminders(t *testing.T) {
	h := t.TempDir()
	c := Config{CLI: "claude", Home: h}
	if !c.first("s", "narration") || c.first("s", "narration") || !c.first("other", "narration") {
		t.Fatal("a reminder should be given once per session")
	}
	start := func(source string) {
		if _, err := Start(c, strings.NewReader(`{"session_id":"s","hook_event_name":"SessionStart","source":"`+source+`"}`)); err != nil {
			t.Fatal(err)
		}
	}
	if start("resume"); c.first("s", "narration") {
		t.Error("only a compaction should reset it")
	}
	if start("compact"); !c.first("s", "narration") {
		t.Error("the agent forgot the reminder, so it should be due again")
	}
	if c.first("other", "narration") {
		t.Error("another session must keep its own state")
	}
}

// Claude reports a subagent's compaction as SessionStart, with the subagent's type.
func TestCompactedExploreGetsConstitutionBack(t *testing.T) {
	h := t.TempDir()
	put(t, filepath.Join(h, "rules.md"), "# Mine\n")
	put(t, filepath.Join(h, ".commissar", "config.json"), `{"constitution":"~/rules.md"}`)
	put(t, filepath.Join(h, ".claude", "CLAUDE.md"), "@~/rules.md\n")
	for agent, want := range map[string]bool{"Explore": true, "general-purpose": false} {
		b, err := Start(Config{CLI: "claude", Home: h}, strings.NewReader(`{"session_id":"s","hook_event_name":"SessionStart","source":"compact","agent_type":"`+agent+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "# Mine") != want {
			t.Errorf("%s: %s", agent, b)
		}
	}
}
