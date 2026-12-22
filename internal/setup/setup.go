package setup

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/sizzlorox/commissar/internal/constitution"
)

const askJSON = `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"ask","permissionDecisionReason":"commissar did not run, so this call was not checked"}}`

type handler struct {
	Type      string `json:"type"`
	Command   string `json:"command"`
	Timeout   int    `json:"timeout"`
	OnFailure string `json:"onFailure,omitempty"`
}

type group struct {
	Matcher string    `json:"matcher,omitempty"`
	Hooks   []handler `json:"hooks"`
}

func binary(home string) string {
	name := "commissar"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(home, ".commissar", "bin", name)
}

func hooksFor(cli, home string) []entry {
	program, guard, after := `"$HOME/.commissar/bin/`+filepath.Base(binary(home))+`"`, "Bash|PowerShell|Monitor|Edit|Write|NotebookEdit|mcp__.*", " || echo '"+askJSON+"'"
	if cli == "codex" {
		program, guard, after = filepath.ToSlash(binary(home)), "^(Bash|exec_command|apply_patch|mcp__.*)$", ""
		if strings.Contains(program, " ") {
			program = `"` + program + `"`
		}
	}
	one := func(verb, matcher, after string, timeout int, onFailure string) entry {
		return entry{value: encode(group{matcher, []handler{{"command", program + " " + verb + " " + cli + after, timeout, onFailure}}})}
	}
	out := []entry{one("hook", guard, after, 10, "block"), one("start", "", "", 10, ""), one("start", "", "", 10, ""), one("review", "", "", 120, "")}
	for i, ev := range []string{"PreToolUse", "SessionStart", "SubagentStart", "Stop"} {
		out[i].event = ev
	}
	return out
}

func settings(home string) map[string]string {
	return map[string]string{
		"claude": filepath.Join(home, ".claude", "settings.json"),
		"codex":  filepath.Join(home, ".codex", "hooks.json"),
	}
}

// Install copies this program to ~/.commissar/bin and adds its hooks to every CLI
// that has a settings folder. Running it again updates an earlier install.
func Install(home, self string, say io.Writer) error {
	if err := place(self, binary(home)); err != nil {
		return err
	}
	found := false
	for _, cli := range []string{"claude", "codex"} {
		file := settings(home)[cli]
		if _, err := os.Stat(filepath.Dir(file)); err != nil {
			continue
		}
		found = true
		if _, err := change(home, file, hooksFor(cli, home)); err != nil {
			return err
		}
		fmt.Fprintf(say, "Hooks are in %s\n", file)
		if cli == "codex" {
			fmt.Fprintln(say, "Open Codex, type /hooks and trust them. Codex ignores them until you do.")
		}
	}
	if !found {
		return errors.New("found neither ~/.claude nor ~/.codex")
	}
	return nil
}

// Uninstall takes out the hooks, the managed block and commissar's own files. It
// keeps what the user may have written: an edited constitution and the backups.
func Uninstall(home string, say io.Writer) error {
	conf, confErr := constitution.Load(home)
	for _, cli := range []string{"claude", "codex"} {
		file := settings(home)[cli]
		changed, err := change(home, file, nil)
		if err != nil {
			return err
		}
		if changed {
			fmt.Fprintf(say, "Removed the hooks from %s\n", file)
		}
	}
	dir := filepath.Join(home, ".commissar")
	own := filepath.Join(dir, "constitution.md")
	// A copy of the user's own file is theirs to keep; the built-in one goes.
	keep := confErr != nil || conf.Constitution != "" && filepath.Clean(conf.Constitution) != own
	if done, err := constitution.Unsync(home, keep); err != nil {
		return err
	} else if done && keep {
		fmt.Fprintln(say, "Left your constitution in ~/.codex/AGENTS.md as plain text.")
	} else if done {
		fmt.Fprintln(say, "Removed the constitution from ~/.codex/AGENTS.md")
	}
	for _, name := range []string{"log", "state", "mode", "config.json"} {
		if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	if b, err := os.ReadFile(own); err == nil && strings.ReplaceAll(string(b), "\r\n", "\n") == strings.ReplaceAll(constitution.Default, "\r\n", "\n") {
		_ = os.Remove(own)
	} else if err == nil {
		fmt.Fprintf(say, "Kept your edited constitution: %s\n", own)
	}
	if _, err := os.Stat(filepath.Join(dir, "backup")); err == nil {
		fmt.Fprintf(say, "Kept the backups of your settings: %s\n", filepath.Join(dir, "backup"))
	}
	fmt.Fprintln(say, "Commissar is uninstalled. Sessions that are open now may show hook errors until you restart them.")
	return removeProgram(home)
}

// removeProgram deletes the program, which on Windows can't happen while it runs.
func removeProgram(home string) error {
	dir := filepath.Join(home, ".commissar")
	if err := os.RemoveAll(filepath.Join(dir, "bin")); err == nil {
		_ = os.Remove(dir) // only when empty
		return nil
	} else if runtime.GOOS != "windows" {
		return err
	}
	cmd := exec.Command("cmd", "/C", `ping -n 3 127.0.0.1 >nul & rd /s /q .commissar\bin & rd .commissar`)
	cmd.Dir = home
	return cmd.Start()
}

// change rewrites one settings file, after a backup.
func change(home, file string, add []entry) (bool, error) {
	b, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) && len(add) == 0 {
		return false, nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if len(add) == 0 && !oursRe.Match(plain(b)) {
		return false, nil
	}
	next, err := rewrite(string(b), add)
	if err != nil {
		return false, fmt.Errorf("%s wasn't changed: %w", file, err)
	}
	if next == string(b) {
		return false, nil
	}
	if len(b) > 0 {
		if err := constitution.WriteFile(filepath.Join(home, ".commissar", "backup", filepath.Base(file)), string(b)); err != nil {
			return false, err
		}
	}
	return true, constitution.WriteFile(file, next)
}

// place copies the program. A running copy can be renamed but not overwritten.
func place(self, target string) error {
	if a, err := os.Stat(self); err == nil {
		if b, err := os.Stat(target); err == nil && os.SameFile(a, b) {
			return nil
		}
	}
	b, err := os.ReadFile(self)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	fresh, old := target+".new", target+".old"
	if err := os.WriteFile(fresh, b, 0o700); err != nil {
		return err
	}
	_ = os.Remove(old)
	if err := os.Rename(target, old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(fresh, target); err != nil {
		return errors.Join(err, os.Rename(old, target))
	}
	_ = os.Remove(old)
	return nil
}
