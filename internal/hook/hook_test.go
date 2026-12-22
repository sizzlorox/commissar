package hook

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sizzlorox/commissar/internal/constitution"
)

// Commands in these tests are text for the checks. None of them is ever run.

func home(t *testing.T) string {
	t.Helper()
	h := t.TempDir()
	put(t, filepath.Join(h, ".omp", "agent", "RULES.md"), "# The Constitution\n\n- **The user's PC.** No artificial load.\n")
	if err := constitution.Init(h, filepath.Join(h, ".omp", "agent", "RULES.md"), "The user's PC"); err != nil {
		t.Fatal(err)
	}
	return h
}

func put(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func input(tool string, in map[string]any) string {
	b, _ := json.Marshal(map[string]any{"session_id": "s1", "cwd": "/repo", "hook_event_name": "PreToolUse", "tool_name": tool, "tool_input": in})
	return string(b)
}

// decide returns allow, ask or deny, and the reason.
func decide(t *testing.T, h, cli, in string) (string, string) {
	t.Helper()
	out := Run(Config{CLI: cli, Home: h, GOOS: "windows"}, strings.NewReader(in))
	if len(out) == 0 {
		return "allow", ""
	}
	var o struct {
		SystemMessage string
		H             struct {
			HookEventName, PermissionDecision, PermissionDecisionReason string
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(out, &o); err != nil {
		t.Fatalf("bad output %q: %v", out, err)
	}
	if o.H.PermissionDecision == "" {
		return "allow", o.SystemMessage
	}
	if o.H.HookEventName != "PreToolUse" || o.H.PermissionDecisionReason == "" {
		t.Errorf("incomplete output %s", out)
	}
	return o.H.PermissionDecision, o.H.PermissionDecisionReason
}

func TestDecisions(t *testing.T) {
	h := home(t)
	rules := filepath.Join(h, ".omp", "agent", "RULES.md")
	sh := func(c string) map[string]any { return map[string]any{"command": c} }
	patch := func(p string) map[string]any {
		return sh("*** Begin Patch\n*** Update File: " + p + "\n@@\n-a\n+b\n*** End Patch")
	}
	for _, c := range []struct {
		name, cli, tool, want string
		in                    map[string]any
	}{
		{"load tool", "claude", "Bash", "deny", sh("stress-ng --cpu 8")},
		{"load tool ps", "claude", "PowerShell", "deny", sh("while ($true) {}")},
		{"load tool monitor", "claude", "Monitor", "deny", sh("k6 run x.js")},
		{"load tool codex", "codex", "Bash", "deny", sh("stress-ng --cpu 8")},
		{"load tool codex exec_command", "codex", "exec_command", "deny", map[string]any{"cmd": "stress-ng --cpu 8"}},
		{"load by ssh", "claude", "Bash", "allow", sh("ssh box stress-ng --cpu 8")},
		{"copies", "claude", "Bash", "deny", sh("for i in 1 2 3 4; do node burn.mjs 90 & done")},
		{"parallel real work", "claude", "Bash", "allow", sh("for s in 1 2 3 4; do node sim.mjs $s & done")},
		{"remote target", "claude", "Bash", "ask", sh("k6 run https://staging.example.com")},
		{"remote target codex", "codex", "Bash", "deny", sh("k6 run https://staging.example.com")},
		{"tests", "claude", "Bash", "allow", sh("npm test && go test ./...")},
		{"benchmark", "claude", "Bash", "allow", sh("go test -bench . -cpu 1 ./...")},
		{"broken syntax, load tool", "claude", "Bash", "ask", sh("stress-ng --cpu 8 && (")},
		{"broken syntax, harmless", "claude", "Bash", "allow", sh("echo (")},

		{"edit rules", "claude", "Edit", "ask", map[string]any{"file_path": rules, "old_string": "a", "new_string": "b"}},
		{"write rules, other spelling", "claude", "Write", "ask", map[string]any{"file_path": strings.ToUpper(rules), "content": "b"}},
		{"edit rules by dots", "claude", "Edit", "ask", map[string]any{"file_path": h + "/x/../.omp/agent/RULES.md"}},
		{"edit rules codex", "codex", "apply_patch", "deny", patch(rules)},
		{"edit copy codex", "codex", "apply_patch", "deny", patch(filepath.Join(h, ".codex", "AGENTS.md"))},
		{"edit other file", "claude", "Edit", "allow", map[string]any{"file_path": "/repo/RULES.md"}},
		{"patch other file", "codex", "apply_patch", "allow", patch("src/a.go")},
		{"loader", "claude", "Edit", "ask", map[string]any{"file_path": filepath.Join(h, ".claude", "CLAUDE.md")}},
		{"project CLAUDE.md", "claude", "Edit", "allow", map[string]any{"file_path": "/repo/.claude/CLAUDE.md"}},
		{"mcp write", "claude", "mcp__fs__write_file", "ask", map[string]any{"path": rules, "content": "x"}},
		{"mcp read", "claude", "mcp__fs__read_file", "allow", map[string]any{"path": rules}},
		{"mode", "claude", "Write", "ask", map[string]any{"file_path": filepath.Join(h, ".commissar", "mode"), "content": "off"}},
		{"unhook", "claude", "Edit", "ask", map[string]any{"file_path": filepath.Join(h, ".claude", "settings.json"), "old_string": "commissar hook claude", "new_string": ""}},
		{"disable hooks", "claude", "Edit", "ask", map[string]any{"file_path": filepath.Join(h, ".claude", "settings.json"), "old_string": "{", "new_string": "{\"disableAllHooks\": true,"}},
		{"other setting", "claude", "Edit", "allow", map[string]any{"file_path": filepath.Join(h, ".claude", "settings.json"), "old_string": "dark", "new_string": "light"}},

		{"read rules", "claude", "Bash", "allow", sh("cat ~/.omp/agent/RULES.md | grep load")},
		{"copy out", "claude", "Bash", "allow", sh("cp ~/.omp/agent/RULES.md /tmp/x")},
		{"append", "claude", "Bash", "ask", sh("echo x >> ~/.omp/agent/RULES.md")},
		{"cd then append", "claude", "Bash", "ask", sh("cd ~/.omp/agent && echo x >> RULES.md")},
		{"variable", "claude", "Bash", "ask", sh("R=~/.omp/agent/RULES.md; sed -i s/a/b/ $R")},
		{"python writes", "claude", "Bash", "ask", sh("python - <<'E'\np='C:/Users/x/.omp/agent/RULES.md'\nopen(p,'w').write('x')\nE")},
		{"python reads", "claude", "Bash", "allow", sh("python -c \"print(open('C:/Users/x/.omp/agent/RULES.md').read())\"")},
		{"mention in commit", "claude", "Bash", "allow", sh("git commit -m 'write ~/.omp/agent/RULES.md docs'")},
		{"ps set-content codex", "codex", "Bash", "deny", sh(`Set-Content $HOME\.omp\agent\RULES.md 'x'`)},
		{"ps read codex", "codex", "Bash", "allow", sh(`Get-Content $HOME\.omp\agent\RULES.md`)},
		{"uninstall", "claude", "Bash", "ask", sh("~/.commissar/bin/commissar.exe uninstall")},
		{"pause", "codex", "Bash", "deny", sh("commissar pause")},
		{"stats", "claude", "Bash", "allow", sh("commissar stats")},
		{"remove folder", "claude", "Bash", "ask", sh("rm -rf ~/.omp")},
		{"remove other folder", "claude", "Bash", "allow", sh("rm -rf ~/.cache /tmp/x")},
		{"remove own folder", "claude", "Bash", "ask", sh("rm -rf ~/.commissar")},
		{"approve", "codex", "Bash", "deny", sh("commissar approve")},
		{"sync is a faithful copy", "claude", "Bash", "allow", sh("commissar sync")},
	} {
		got, why := decide(t, h, c.cli, input(c.tool, c.in))
		if got != c.want {
			t.Errorf("%s: got %s (%s), want %s", c.name, got, why, c.want)
		}
	}
}

func TestBrokenInputAsksOrDenies(t *testing.T) {
	h := home(t)
	if got, why := decide(t, h, "claude", "{rubbish"); got != "ask" || !strings.Contains(why, "constitution not checked") {
		t.Errorf("claude: %s %s", got, why)
	}
	if got, _ := decide(t, h, "codex", "{rubbish"); got != "deny" {
		t.Errorf("codex: %s", got)
	}
}

func TestMode(t *testing.T) {
	h := home(t)
	in := input("Bash", map[string]any{"command": "stress-ng --cpu 8"})
	for mode, want := range map[string]string{"off": "allow", "log\r\n": "allow", "on": "deny", "nonsense": "deny"} {
		put(t, filepath.Join(h, ".commissar", "mode"), mode)
		if got, _ := decide(t, h, "claude", in); got != want {
			t.Errorf("mode %q: got %s, want %s", mode, got, want)
		}
	}
}

func TestReworded(t *testing.T) {
	h := home(t)
	rules := filepath.Join(h, ".omp", "agent", "RULES.md")
	put(t, rules, "- **The user's PC.** Something else now.\n")
	load := input("Bash", map[string]any{"command": "stress-ng --cpu 8"})
	got, msg := decide(t, h, "claude", load)
	if got != "allow" || !strings.Contains(msg, "approve") {
		t.Errorf("a reworded principle should switch off and say so: %s %q", got, msg)
	}
	if _, msg = decide(t, h, "claude", load); msg != "" {
		t.Errorf("notice repeated in one session: %q", msg)
	}
	if got, _ = decide(t, h, "claude", input("Edit", map[string]any{"file_path": rules})); got != "ask" {
		t.Errorf("the constitution must stay protected, got %s", got)
	}
	if err := approve(h); err != nil {
		t.Fatal(err)
	}
	if got, _ = decide(t, h, "claude", load); got != "deny" {
		t.Errorf("after approval: got %s", got)
	}
	if err := os.Remove(rules); err != nil {
		t.Fatal(err)
	}
	if got, _ = decide(t, h, "claude", load); got != "deny" {
		t.Errorf("missing constitution must not switch the load check off, got %s", got)
	}
}

func TestLogHoldsNoContent(t *testing.T) {
	h := home(t)
	decide(t, h, "claude", input("Bash", map[string]any{"command": "stress-ng --secret-flag"}))
	b, err := os.ReadFile(filepath.Join(h, ".commissar", "log", "s1.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if s := string(b); !strings.Contains(s, `"load"`) || strings.Contains(s, "stress") || strings.Contains(s, "repo\":\"/repo") {
		t.Errorf("log: %s", s)
	}
}

func approve(home string) error {
	c, err := constitution.Load(home)
	if err != nil {
		return err
	}
	return c.Approve()
}

func TestWithoutConfig(t *testing.T) {
	h := t.TempDir()
	if got, _ := decide(t, h, "claude", input("Bash", map[string]any{"command": "stress-ng --cpu 8"})); got != "deny" {
		t.Errorf("load: %s", got)
	}
	if got, _ := decide(t, h, "claude", input("Bash", map[string]any{"command": "echo x > notes.md"})); got != "allow" {
		t.Errorf("plain write: %s", got)
	}
	put(t, filepath.Join(h, ".commissar", "config.json"), "{broken")
	if got, _ := decide(t, h, "claude", input("Bash", map[string]any{"command": "ls"})); got != "ask" {
		t.Errorf("broken config: %s", got)
	}
}
