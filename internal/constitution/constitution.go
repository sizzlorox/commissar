// Package constitution reads the user's constitution and keeps the Codex copy of
// it in step. It never writes to the constitution itself.
package constitution

import (
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Default is the constitution that ships with commissar.
//
//go:embed default.md
var Default string

// DefaultLoadPrinciple is the principle behind the load check in Default.
const DefaultLoadPrinciple = "The user's PC"

const (
	begin = "<!-- commissar:begin (managed copy; edit your constitution, not this block) -->"
	end   = "<!-- commissar:end -->"
)

// Config is ~/.commissar/config.json.
type Config struct {
	// Constitution is the path of the user's constitution. Empty means Default.
	Constitution string `json:"constitution,omitempty"`
	// LoadPrinciple names the principle behind the load check. When its wording
	// changes, the check stays off until the user approves it again.
	LoadPrinciple string `json:"load_principle,omitempty"`
	// Approved is the fingerprint of the wording the user approved.
	Approved string `json:"approved,omitempty"`

	// ReviewModel is the model that reviews finished turns. Empty means DefaultReviewModel
	// in Claude, and Codex's own default in Codex.
	ReviewModel string `json:"review_model,omitempty"`

	home string
}

// DefaultReviewModel reviews turns in Claude.
const DefaultReviewModel = "sonnet"

func configPath(home string) string { return filepath.Join(home, ".commissar", "config.json") }
func codexPath(home string) string  { return filepath.Join(home, ".codex", "AGENTS.md") }

// Load reads the config. A missing file is an empty config, not an error.
func Load(home string) (Config, error) {
	c := Config{home: home}
	b, err := os.ReadFile(configPath(home))
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &c)
	}
	if strings.HasPrefix(c.Constitution, "~/") {
		c.Constitution = filepath.Join(home, c.Constitution[2:])
	}
	return c, err
}

// Init writes the first config and approves the current wording. An empty path
// installs Default as ~/.commissar/constitution.md, for the user to edit. It
// refuses to replace an existing config.
func Init(home, path, loadPrinciple string) error {
	if _, err := os.Stat(configPath(home)); err == nil {
		return errors.New("already set up; edit ~/.commissar/config.json to change it")
	}
	if path == "" {
		path = filepath.Join(home, ".commissar", "constitution.md")
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			if err := WriteFile(path, Default); err != nil {
				return err
			}
		}
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	c := Config{Constitution: abs, LoadPrinciple: loadPrinciple, home: home}
	if _, err := c.read(); err != nil {
		return err
	}
	return c.Approve()
}

// Text returns the constitution.
func (c Config) Text() (string, error) { return c.read() }

func (c Config) read() (string, error) {
	if c.Constitution == "" {
		return strings.ReplaceAll(Default, "\r\n", "\n"), nil
	}
	b, err := os.ReadFile(c.Constitution)
	return strings.ReplaceAll(string(b), "\r\n", "\n"), err
}

// Session returns the text a new session or subagent still needs, or "" when its
// CLI already loads the constitution. Claude's Explore and Plan subagents skip
// CLAUDE.md, so they always need it.
func (c Config) Session(cli, agent string) (string, error) {
	// Set by tools that start agents without the user's memory files.
	if os.Getenv("COMMISSAR_START") == "always" {
		cli = "bare"
	}
	own := cli == "bare" || agent == "Explore" || agent == "Plan"
	if cli == "codex" {
		b, _ := os.ReadFile(codexPath(c.home))
		if strings.Contains(string(b), begin) {
			return "", nil
		}
	} else if b, _ := os.ReadFile(filepath.Join(c.home, ".claude", "CLAUDE.md")); !own && c.imported(string(b)) {
		return "", nil
	}
	text, err := c.read()
	if err != nil {
		return "", err
	}
	return "The user's constitution. It binds you and every subagent you start.\n\n" + text, nil
}

// imported reports whether a CLAUDE.md has an @import line for the constitution.
func (c Config) imported(claudeMD string) bool {
	if c.Constitution == "" {
		return false
	}
	for _, l := range strings.Split(claudeMD, "\n") {
		p, ok := strings.CutPrefix(strings.TrimSpace(l), "@")
		if rest, tilde := strings.CutPrefix(p, "~/"); tilde {
			p = filepath.Join(c.home, rest)
		}
		if ok && strings.EqualFold(filepath.Clean(p), filepath.Clean(c.Constitution)) {
			return true
		}
	}
	return false
}

// LoadText returns the current wording of the load principle, or "" when it is gone.
func (c Config) LoadText() (string, error) {
	text, err := c.read()
	if err != nil {
		return "", err
	}
	name := strings.ReplaceAll(c.LoadPrinciple, "’", "'")
	for _, l := range strings.Split(text, "\n") {
		if l = strings.TrimSpace(l); strings.HasPrefix(strings.TrimLeft(strings.ReplaceAll(l, "’", "'"), "-*#0123456789. "), name) {
			return l, nil
		}
	}
	return "", nil
}

func fingerprint(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

// Reworded reports whether the load principle changed since it was approved. An
// unreadable constitution is not a rewording, so the check stays on.
func (c Config) Reworded() bool {
	if c.LoadPrinciple == "" {
		return false
	}
	text, err := c.LoadText()
	return err == nil && c.Approved != fingerprint(text)
}

// Approve records that the user accepts the load check for the current wording.
func (c Config) Approve() error {
	if c.LoadPrinciple != "" {
		text, err := c.LoadText()
		if err != nil {
			return err
		}
		if text == "" {
			return fmt.Errorf("no principle named %q in %s", c.LoadPrinciple, c.Constitution)
		}
		c.Approved = fingerprint(text)
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	return WriteFile(configPath(c.home), string(b)+"\n")
}

// WriteFile replaces a file in one step, so a crash can't leave half of it.
func WriteFile(path, text string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".commissar-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(text)
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Sync puts the constitution in a marked block of the Codex instructions. It
// reports whether the copy was out of date, and only changes it when apply is set.
func (c Config) Sync(apply bool) (drift bool, err error) {
	rules, err := c.read()
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(rules) == "" {
		return false, errors.New("the constitution is empty; nothing was copied")
	}
	raw, err := os.ReadFile(codexPath(c.home))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	old := strings.ReplaceAll(string(raw), "\r\n", "\n")
	before, after, err := around(old, rules)
	if err != nil {
		return true, err
	}
	next := before + begin + "\n" + strings.TrimRight(rules, "\n") + "\n" + end + "\n" + after
	if next == old {
		return false, nil
	}
	if !apply {
		return true, nil
	}
	if len(raw) > 0 {
		if err := WriteFile(filepath.Join(c.home, ".commissar", "backup", "AGENTS.md"), string(raw)); err != nil {
			return true, err
		}
	}
	if strings.Contains(string(raw), "\r\n") {
		next = strings.ReplaceAll(next, "\n", "\r\n")
	}
	return true, WriteFile(codexPath(c.home), next)
}

// Unsync undoes Sync. It drops the managed block, or only its markers when the
// text should stay.
func Unsync(home string, keepText bool) (bool, error) {
	b, err := os.ReadFile(codexPath(home))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	text := strings.ReplaceAll(string(b), "\r\n", "\n")
	i, j := strings.Index(text, begin), strings.Index(text, end)
	if i < 0 || j < i {
		return false, nil
	}
	body := strings.TrimPrefix(text[i+len(begin):j], "\n")
	after := strings.TrimPrefix(text[j+len(end):], "\n")
	if !keepText {
		body, after = "", strings.TrimPrefix(after, "\n")
	}
	text = text[:i] + body + after
	if strings.Contains(string(b), "\r\n") {
		text = strings.ReplaceAll(text, "\n", "\r\n")
	}
	return true, WriteFile(codexPath(home), text)
}

// around returns the text before and after the managed copy. A copy made by hand,
// without markers, is accepted only when every line of it is in the constitution.
func around(old, rules string) (before, after string, err error) {
	if i := strings.Index(old, begin); i >= 0 {
		j := strings.Index(old[i:], end)
		if j < 0 {
			return "", "", errors.New("AGENTS.md has a begin marker but no end marker; fix it by hand")
		}
		return old[:i], strings.TrimPrefix(old[i+j+len(end):], "\n"), nil
	}
	known := map[string]bool{"": true}
	var first, last string
	for _, l := range strings.Split(rules, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			known[l] = true
			last = l
			if first == "" {
				first = l
			}
		}
	}
	lines := strings.SplitAfter(old, "\n")
	from, to := -1, -1
	for i, l := range lines {
		switch l = strings.TrimSpace(l); {
		case l == first && from < 0:
			from = i
		case l == last && from >= 0:
			to = i
		}
	}
	if from < 0 {
		if old != "" {
			old = "\n" + old
		}
		return "", old, nil
	}
	if to < 0 {
		return "", "", errors.New("AGENTS.md starts a copy of the constitution, but its end wasn't found; fix it by hand")
	}
	for _, l := range lines[from : to+1] {
		if !known[strings.TrimSpace(l)] {
			return "", "", fmt.Errorf("AGENTS.md has text inside the copy that isn't in the constitution, so nothing was changed: %.80q", strings.TrimSpace(l))
		}
	}
	return strings.Join(lines[:from], ""), strings.Join(lines[to+1:], ""), nil
}

// Compare lists principles whose wording is missing from another file.
func (c Config) Compare(file string) ([]string, error) {
	rules, err := c.read()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	plain := func(s string) string {
		return strings.Join(strings.Fields(strings.NewReplacer("**", "", "’", "'").Replace(s)), " ")
	}
	text := plain(string(b))
	var missing []string
	for _, l := range strings.Split(rules, "\n") {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "- ") && !strings.Contains(text, plain(l)) {
			missing = append(missing, l)
		}
	}
	return missing, nil
}
