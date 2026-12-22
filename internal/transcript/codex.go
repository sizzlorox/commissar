package transcript

import (
	"bytes"
	"encoding/json"
	"sort"
	"strings"
	"time"
)

type codexRecord struct {
	Type      string
	Timestamp time.Time
	Payload   struct {
		Type   string
		Model  string
		Source json.RawMessage
		Item   codexItem
	}
}

type codexItem struct {
	Type, Phase, Cwd, Status, Tool string
	Content                        []struct{ Text string }
	Command                        []string
	Output                         string `json:"aggregated_output"`
	Exit                           *int   `json:"exit_code"`
	Changes                        map[string]struct {
		Type, Content string
		Diff          string `json:"unified_diff"`
	}
}

// ReadCodex reads one Codex rollout file.
func ReadCodex(path string) (Session, error) {
	s := Session{CLI: "codex"}
	b := newBuilder()
	model := ""
	err := eachLine(path, func(line []byte) error {
		head := line[:min(len(line), 200)]
		if bytes.Contains(head, []byte(`"world_state"`)) {
			return nil
		}
		if bytes.Contains(head, []byte(`"response_item"`)) || bytes.Contains(head, []byte(`"token_`)) {
			return nil // event_msg items carry the same calls with exit codes
		}
		var r codexRecord
		if json.Unmarshal(line, &r) != nil {
			return nil
		}
		switch {
		case r.Type == "session_meta":
			s.Automated = string(r.Payload.Source) == `"exec"`
			s.Subagent = bytes.Contains(r.Payload.Source, []byte("subagent"))
		case r.Type == "turn_context":
			model = r.Payload.Model
			b.model(model)
		case r.Payload.Type == "task_started":
			b.start("", r.Timestamp)
		case r.Payload.Type == "item_completed":
			codexAdd(b, r.Payload.Item, r.Timestamp)
			b.model(model)
		}
		return nil
	})
	s.Turns = b.finish()
	return s, err
}

func codexAdd(b *builder, it codexItem, at time.Time) {
	e := &Event{Time: at, Cwd: strings.TrimPrefix(it.Cwd, "file:///"), Before: -1, After: -1}
	var text string
	for _, c := range it.Content {
		text += c.Text
	}
	switch it.Type {
	case "UserMessage":
		if n := len(b.turns); n > 0 && b.turns[n-1].Prompt == "" {
			b.turns[n-1].Prompt = text
		}
		return
	case "AgentMessage":
		e.Kind, e.Text = Say, text
	case "CommandExecution":
		if len(it.Command) == 0 {
			return
		}
		e.Kind, e.Text = Command, it.Command[len(it.Command)-1]
		shell := strings.ToLower(it.Command[0])
		e.PowerShell = strings.Contains(shell, "powershell") || strings.Contains(shell, "pwsh")
		e.Output = tail(it.Output, 4000)
		if it.Exit == nil || *it.Exit < 0 {
			e.Failed = true
		} else {
			e.ExitKnown, e.Exit = true, *it.Exit
		}
	case "FileChange":
		var paths []string
		for p := range it.Changes {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		for _, p := range paths {
			c := it.Changes[p]
			if c.Type == "delete" {
				delete(b.length, strings.ToLower(p))
				continue
			}
			ed := *e
			ed.Kind, ed.Path, ed.Text, ed.Failed = Edit, p, c.Type, it.Status != "completed"
			if c.Type == "add" {
				ed.Before, ed.After, ed.Generated = 0, lines(c.Content), generated(c.Content)
				b.length[strings.ToLower(p)] = ed.After
			} else {
				var delta int
				ed.Removed, ed.Added, delta = changed(strings.Split(c.Diff, "\n"))
				b.setLength(&ed, delta)
			}
			b.add(&ed)
		}
		return
	case "McpToolCall":
		e.Kind, e.Text = Tool, "mcp__"+it.Tool
	default:
		return
	}
	b.add(e)
}
