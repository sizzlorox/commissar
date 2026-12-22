// Package setup adds commissar to the settings of Claude Code and Codex, and
// takes it out again without touching anything else in them.
package setup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// field keeps the order of an object's keys, which a Go map would lose.
type field struct {
	key   string
	value json.RawMessage
}

func fields(raw json.RawMessage) ([]field, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil, errors.New("expected a JSON object")
	}
	var out []field
	for d.More() {
		k, err := d.Token()
		if err != nil {
			return nil, err
		}
		var v json.RawMessage
		if err := d.Decode(&v); err != nil {
			return nil, err
		}
		out = append(out, field{k.(string), v})
	}
	return out, nil
}

func object(fs []field) json.RawMessage {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, f := range fs {
		if i > 0 {
			b.WriteByte(',')
		}
		b.Write(encode(f.key))
		b.WriteByte(':')
		b.Write(f.value)
	}
	b.WriteByte('}')
	return b.Bytes()
}

// encode is json.Marshal without turning & < > into escapes.
func encode(v any) json.RawMessage {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(v)
	return bytes.TrimSpace(b.Bytes())
}

func get(fs []field, key string) int {
	for i, f := range fs {
		if f.key == key {
			return i
		}
	}
	return -1
}

var oursRe = regexp.MustCompile(`commissar(?:\.exe)?["']?\s+(?:hook|start|review)\s+(?:claude|codex)\b`)

type entry struct {
	event string
	value json.RawMessage
}

// rewrite takes commissar's hooks out of a settings file and adds the given ones.
func rewrite(text string, add []entry) (string, error) {
	text, bom := strings.CutPrefix(text, "\ufeff")
	crlf := strings.Contains(text, "\r\n")
	if strings.TrimSpace(text) == "" {
		text = "{}\n"
	}
	if !json.Valid([]byte(text)) {
		return "", errors.New("the file isn't plain JSON")
	}
	root, err := fields(json.RawMessage(text))
	if err != nil {
		return "", err
	}
	at := get(root, "hooks")
	var hooks []field
	if at >= 0 {
		if hooks, err = fields(root[at].value); err != nil {
			return "", fmt.Errorf("hooks: %w", err)
		}
	}
	var kept []field
	for _, ev := range hooks {
		var groups []json.RawMessage
		if json.Unmarshal(ev.value, &groups) != nil || !oursRe.Match(plain(ev.value)) {
			kept = append(kept, ev)
			continue
		}
		left := []json.RawMessage{}
		for _, g := range groups {
			if g, err = without(g); err != nil {
				return "", err
			}
			if g != nil {
				left = append(left, g)
			}
		}
		if len(left) > 0 {
			kept = append(kept, field{ev.key, encode(left)})
		}
	}
	for _, a := range add {
		i := get(kept, a.event)
		if i < 0 {
			kept = append(kept, field{a.event, encode([]json.RawMessage{a.value})})
			continue
		}
		var groups []json.RawMessage
		if err := json.Unmarshal(kept[i].value, &groups); err != nil {
			return "", fmt.Errorf("%s: %w", a.event, err)
		}
		kept[i].value = encode(append(groups, a.value))
	}
	switch {
	case at >= 0 && len(kept) == 0 && len(hooks) > 0:
		root = append(root[:at], root[at+1:]...)
	case at >= 0:
		root[at].value = object(kept)
	case len(kept) > 0:
		root = append(root, field{"hooks", object(kept)})
	}
	var b bytes.Buffer
	if err := json.Indent(&b, object(root), "", indent(text)); err != nil {
		return "", err
	}
	out := b.String()
	if strings.HasSuffix(text, "\n") {
		out += "\n"
	}
	if crlf {
		out = strings.ReplaceAll(out, "\n", "\r\n")
	}
	if bom {
		out = "\ufeff" + out
	}
	return out, nil
}

// plain undoes the escaped quotes inside JSON strings, for matching.
func plain(raw json.RawMessage) []byte { return bytes.ReplaceAll(raw, []byte(`\"`), []byte(`"`)) }

// without returns a hook group minus commissar's hooks, or nil when none are left.
func without(group json.RawMessage) (json.RawMessage, error) {
	fs, err := fields(group)
	if err != nil {
		return nil, err
	}
	i := get(fs, "hooks")
	if i < 0 {
		return group, nil
	}
	var hooks []json.RawMessage
	if err := json.Unmarshal(fs[i].value, &hooks); err != nil {
		return nil, err
	}
	left := []json.RawMessage{}
	for _, h := range hooks {
		if !oursRe.Match(plain(h)) {
			left = append(left, h)
		}
	}
	if len(left) == len(hooks) {
		return group, nil
	}
	if len(left) == 0 {
		return nil, nil
	}
	fs[i].value = encode(left)
	return object(fs), nil
}

func indent(text string) string {
	if _, rest, ok := strings.Cut(text, "\n"); ok {
		if n := len(rest) - len(strings.TrimLeft(rest, " \t")); n > 0 {
			return rest[:n]
		}
	}
	return "  "
}
