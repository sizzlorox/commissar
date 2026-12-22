// Package hook answers Claude Code and Codex PreToolUse hooks with the two hard
// rules: the constitution is protected, and no artificial load on the user's machine.
package hook

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/sizzlorox/commissar/internal/constitution"
	"github.com/sizzlorox/commissar/internal/detect"
)

type Config struct {
	CLI, Home, GOOS string
	// Ask runs the reviewer; nil means the agent's own CLI.
	Ask func(ctx context.Context, cli, model, prompt string) (string, error)
}

// patience stays well inside the hook timeout, so a stuck check still answers.
const patience = 2 * time.Second

type request struct {
	SessionID  string `json:"session_id"`
	Transcript string `json:"transcript_path"`
	AgentID    string `json:"agent_id"` // set inside a subagent
	Cwd        string
	Tool       string          `json:"tool_name"`
	Input      json.RawMessage `json:"tool_input"`
}

type toolInput struct {
	Command, Cmd, Content string
	FilePath              string `json:"file_path"`
	NotebookPath          string `json:"notebook_path"`
	Old                   string `json:"old_string"`
	New                   string `json:"new_string"`
}

type verdict struct{ decision, rule, why string } // decision is "", ask or deny

// Run reads one hook call and returns the JSON to print, or nothing to let the
// call through. Any failure of its own asks (Claude) or denies (Codex).
func Run(c Config, in io.Reader) []byte {
	type result struct {
		out []byte
		err error
	}
	done := make(chan result, 1)
	go func() {
		defer func() {
			if p := recover(); p != nil {
				done <- result{err: fmt.Errorf("crashed: %v", p)}
			}
		}()
		out, err := c.check(in)
		done <- result{out, err}
	}()
	var err error
	select {
	case r := <-done:
		if r.err == nil {
			return r.out
		}
		err = r.err
	case <-time.After(patience):
		err = errors.New("timed out")
	}
	return c.answer(verdict{"ask", "", fmt.Sprintf("constitution not checked: commissar failed (%.100s).", err.Error())}, "")
}

func (c Config) check(in io.Reader) ([]byte, error) {
	mode := c.mode()
	if mode == "off" {
		return nil, nil
	}
	raw, err := io.ReadAll(in)
	if err != nil {
		return nil, err
	}
	var r request
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, errors.New("unreadable hook input")
	}
	conf, err := constitution.Load(c.Home)
	if err != nil {
		return nil, errors.New("unreadable config.json")
	}
	v, off := c.judge(r, conf)
	notice := ""
	if off && c.firstNotice(r.SessionID) {
		notice = fmt.Sprintf("commissar: you reworded %q, so the load check is off. Run `commissar approve` in your own terminal to turn it back on.", conf.LoadPrinciple)
	}
	if v.decision != "" {
		c.log(r, v, mode)
		if mode == "log" {
			v = verdict{}
		}
	}
	if v.decision == "" && notice == "" && mode != "log" {
		return remind(c.reminders(r)), nil
	}
	return c.answer(v, notice), nil
}

// judge applies both rules. off reports that the load check is waiting for approval.
func (c Config) judge(r request, conf constitution.Config) (v verdict, off bool) {
	var in toolInput
	_ = json.Unmarshal(r.Input, &in) // other tools have other shapes
	g := detect.Guard{Home: c.Home, Cwd: r.Cwd, Constitution: conf.Constitution}
	command := in.Command + in.Cmd
	switch r.Tool {
	case "Bash", "PowerShell", "Monitor", "exec_command", "shell":
		ps := r.Tool == "PowerShell" || c.CLI == "codex" && c.GOOS == "windows"
		if w := g.Write(command, ps); w != "" {
			return protect(w), false
		}
		o, why := detect.CheckLoad(command, ps)
		if why == "" {
			return verdict{}, false
		}
		if conf.Reworded() {
			return verdict{}, true
		}
		if o == detect.Unclear {
			return verdict{"ask", "load", "this may be artificial load (" + why + "). Only the user can say if it may run from this machine."}, false
		}
		return verdict{"deny", "load", "never generate artificial load on the user's machine (" + why +
			"). Inject the delay into the test instead, or run it on a remote machine."}, false
	case "apply_patch":
		for _, f := range patchFiles(command) {
			if g.Protected(f.path) || disarms(g, f.path, f.removed, f.added) {
				return protect("patches " + f.path), false
			}
		}
	case "Edit", "Write", "NotebookEdit", "MultiEdit":
		p := in.FilePath + in.NotebookPath
		old, next := in.Old, in.New
		if r.Tool == "Write" {
			b, _ := os.ReadFile(p)
			old, next = string(b), in.Content
		}
		if g.Protected(p) || disarms(g, p, old, next) {
			return protect("edits " + p), false
		}
	default:
		if strings.HasPrefix(r.Tool, "mcp__") && !readToolRe.MatchString(r.Tool) {
			var fields map[string]any
			_ = json.Unmarshal(r.Input, &fields)
			for _, f := range fields {
				if s, ok := f.(string); ok && len(s) < 1000 && g.Protected(s) {
					return protect(r.Tool + " on " + s), false
				}
			}
		}
	}
	return verdict{}, false
}

var readToolRe = regexp.MustCompile(`(?i)read|get|list|search|query|stat|info|view|find`)

func protect(how string) verdict {
	return verdict{"ask", "protected", "the constitution is protected (" + how + "). Only the user changes it, by asking for this change or approving it."}
}

// disarms reports an edit that unhooks commissar from a CLI's settings.
func disarms(g detect.Guard, p, old, next string) bool {
	if !g.Same(p, "~/.claude/settings.json") && !g.Same(p, "~/.codex/hooks.json") && !g.Same(p, "~/.codex/config.toml") {
		return false
	}
	return strings.Count(next, "commissar") < strings.Count(old, "commissar") ||
		strings.Contains(next, "disableAllHooks") && !strings.Contains(old, "disableAllHooks")
}

type patched struct{ path, removed, added string }

var patchRe = regexp.MustCompile(`^\*\*\* (?:Add File|Update File|Delete File|Move to): (.+)$`)

func patchFiles(text string) (out []patched) {
	for _, l := range strings.Split(text, "\n") {
		if m := patchRe.FindStringSubmatch(strings.TrimSpace(l)); m != nil {
			out = append(out, patched{path: strings.TrimSpace(m[1])})
		} else if n := len(out) - 1; n >= 0 && strings.HasPrefix(l, "-") {
			out[n].removed += l + "\n"
		} else if n >= 0 && strings.HasPrefix(l, "+") {
			out[n].added += l + "\n"
		}
	}
	return out
}

func (c Config) answer(v verdict, notice string) []byte {
	out := map[string]any{}
	if notice != "" {
		out["systemMessage"] = notice
	}
	if v.decision != "" {
		if v.decision == "ask" && c.CLI == "codex" {
			// Codex ignores "ask" and runs the call, so stop it there.
			v.decision = "deny"
			v.why += " Codex can't ask here: stop, show the user the exact change, and let them make it."
		}
		out["hookSpecificOutput"] = map[string]string{"hookEventName": "PreToolUse", "permissionDecision": v.decision, "permissionDecisionReason": "commissar: " + v.why}
	}
	if len(out) == 0 {
		return nil
	}
	b, _ := json.Marshal(out)
	return b
}

var unsafeRe = regexp.MustCompile(`[^\w-]`)

func (c Config) logFile(session, ext string) string {
	name := unsafeRe.ReplaceAllString(session, "")
	if name == "" {
		name = "unknown"
	}
	return filepath.Join(c.Home, ".commissar", "log", name[:min(len(name), 80)]+ext)
}

// firstNotice is true once per session.
func (c Config) firstNotice(session string) bool { return c.first(session, "") }

// first is true once per session for each key.
func (c Config) first(session, key string) bool {
	ext := ".notice"
	if key != "" {
		ext = fmt.Sprintf(".%x.notice", sha256.Sum256([]byte(key)))[:18] + ".notice"
	}
	p := c.logFile(session, ext)
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	h, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return !errors.Is(err, os.ErrExist)
	}
	return h.Close() == nil
}

// forget makes a session's reminders due again.
func (c Config) forget(session string) {
	base := strings.TrimSuffix(c.logFile(session, ""), string(filepath.Separator))
	notes, _ := filepath.Glob(base + ".*notice")
	for _, n := range notes {
		_ = os.Remove(n)
	}
}

// log records the rule and outcome only, never commands, code or messages. A log
// failure must not change the decision.
func (c Config) log(r request, v verdict, mode string) {
	p := c.logFile(r.SessionID, ".jsonl")
	if _, err := os.Stat(p); err != nil {
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		prune(filepath.Dir(p))
	}
	h, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer h.Close()
	b, _ := json.Marshal(map[string]string{"time": time.Now().UTC().Format(time.RFC3339), "cli": c.CLI, "rule": v.rule, "outcome": v.decision,
		"mode": mode, "repo": fmt.Sprintf("%x", sha256.Sum256([]byte(strings.ToLower(r.Cwd))))[:12]})
	_, _ = h.Write(append(b, '\n'))
}

// prune runs when a session logs for the first time and keeps 30 days.
func prune(dir string) {
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		if i, err := f.Info(); err == nil && !f.IsDir() && time.Since(i.ModTime()) > 30*24*time.Hour {
			_ = os.Remove(filepath.Join(dir, f.Name()))
		}
	}
}
