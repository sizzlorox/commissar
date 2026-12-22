package transcript

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type claudeRecord struct {
	Type        string
	UUID        string
	Timestamp   time.Time
	Cwd         string
	Entrypoint  string
	IsMeta      bool
	IsCompact   bool `json:"isCompactSummary"`
	IsSidechain bool
	Source      string `json:"promptSource"`
	Origin      struct{ Kind string }
	Message     struct {
		Model   string
		Content json.RawMessage
	}
	Result json.RawMessage `json:"toolUseResult"`
}

type claudeBlock struct {
	Type, Text, ID, Name string
	Input                json.RawMessage
	ToolUseID            string `json:"tool_use_id"`
	IsError              bool   `json:"is_error"`
	Content              json.RawMessage
}

type hunk struct{ Lines []string }

type claudeResult struct {
	FilePath        string
	Type            string
	Content         json.RawMessage
	OriginalFile    *string
	StructuredPatch []hunk
	File            struct {
		FilePath   string
		TotalLines int
	}
	HiddenRunFailure string
	BackgroundTaskID string `json:"backgroundTaskId"`
	BashEditDiff     struct {
		Files []struct {
			FilePath string
			Hunks    []hunk
		}
	}
}

var (
	exitRe     = regexp.MustCompile(`^Exit code (\d+)`)
	assistantB = []byte(`"type":"assistant"`)
	userB      = []byte(`"type":"user"`)
)

// ReadClaude reads one Claude Code session or subagent file.
func ReadClaude(path string) (Session, error) {
	s := Session{CLI: "claude"}
	b := newBuilder()
	seen := map[string]bool{}
	calls := map[string]*Event{}
	entry := ""
	err := eachLine(path, func(line []byte) error {
		if !bytes.Contains(line, assistantB) && !bytes.Contains(line, userB) {
			return nil
		}
		var r claudeRecord
		if json.Unmarshal(line, &r) != nil {
			return nil // some bookkeeping records use other shapes
		}
		if entry == "" {
			entry = r.Entrypoint
		}
		s.Subagent = s.Subagent || r.IsSidechain
		if r.UUID != "" {
			if seen[r.UUID] {
				return nil
			}
			seen[r.UUID] = true
		}
		switch r.Type {
		case "attachment":
		case "assistant":
			claudeAssistant(b, r, calls)
		case "user":
			claudeUser(b, r, calls)
		}
		return nil
	})
	s.Automated = strings.HasPrefix(entry, "sdk")
	s.Turns = b.finish()
	return s, err
}

func claudeAssistant(b *builder, r claudeRecord, calls map[string]*Event) {
	var blocks []claudeBlock
	if json.Unmarshal(r.Message.Content, &blocks) != nil {
		return
	}
	for _, c := range blocks {
		e := &Event{Time: r.Timestamp, Cwd: r.Cwd, Before: -1, After: -1}
		switch c.Type {
		case "text":
			if strings.TrimSpace(c.Text) == "" {
				continue
			}
			e.Kind, e.Text = Say, c.Text
		case "tool_use":
			var in struct {
				Command, Prompt string
				FilePath        string `json:"file_path"`
				Subagent        string `json:"subagent_type"`
			}
			_ = json.Unmarshal(c.Input, &in)
			switch c.Name {
			case "Bash", "PowerShell":
				e.Kind, e.Text, e.PowerShell = Command, in.Command, c.Name == "PowerShell"
			case "Edit", "Write", "MultiEdit":
				e.Kind, e.Path, e.Text = Edit, in.FilePath, c.Name
			case "Agent", "Task":
				e.Kind, e.Text, e.Inherits = Spawn, in.Prompt, in.Subagent == "fork"
			case "SubagentHandback", "StructuredOutput":
				e.Kind, e.Text = Say, string(c.Input) // this is the agent's final report
			default:
				e.Kind, e.Text, e.Path = Tool, c.Name, in.FilePath
			}
			calls[c.ID] = e
		default:
			continue
		}
		b.add(e)
		b.model(r.Message.Model)
	}
}

func claudeUser(b *builder, r claudeRecord, calls map[string]*Event) {
	var blocks []claudeBlock
	var text string
	if json.Unmarshal(r.Message.Content, &text) != nil {
		_ = json.Unmarshal(r.Message.Content, &blocks)
	}
	isResult := false
	for _, c := range blocks {
		if c.Type == "tool_result" {
			isResult = true
			if e := calls[c.ToolUseID]; e != nil {
				claudeToolResult(b, e, c, r.Result)
			}
		} else if c.Type == "text" {
			text += c.Text
		}
	}
	if isResult || r.IsMeta || r.IsCompact {
		return
	}
	prompted := r.Origin.Kind == "human" || r.Origin.Kind == "" && r.Source != ""
	if prompted || len(b.turns) == 0 && !strings.HasPrefix(text, "<") {
		b.start(text, r.Timestamp)
	}
}

func resultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct{ Text string }
	_ = json.Unmarshal(raw, &parts)
	for _, p := range parts {
		s += p.Text + "\n"
	}
	return s
}

func claudeToolResult(b *builder, e *Event, c claudeBlock, raw json.RawMessage) {
	var res claudeResult
	_ = json.Unmarshal(raw, &res) // a plain string when the call was refused
	if e.Kind == Tool && res.File.TotalLines > 0 {
		b.length[strings.ToLower(res.File.FilePath)] = res.File.TotalLines
	}
	switch e.Kind {
	case Command:
		out := resultText(c.Content)
		e.Output = tail(out, 4000)
		e.HidFailure = res.HiddenRunFailure == "tests"
		if !c.IsError {
			e.ExitKnown = res.BackgroundTaskID == ""
		} else if m := exitRe.FindStringSubmatch(out); m != nil {
			e.ExitKnown = true
			e.Exit, _ = strconv.Atoi(m[1])
		} else {
			e.Failed = true
		}
		for _, f := range res.BashEditDiff.Files {
			ed := &Event{Kind: Edit, Time: e.Time, Cwd: e.Cwd, Path: f.FilePath, Text: "shell"}
			setPatch(b, ed, f.Hunks)
			// Before the command: one command can both edit and then test.
			b.insertBefore(e, ed)
		}
	case Edit:
		if c.IsError {
			e.Failed = true
			return
		}
		var content string
		_ = json.Unmarshal(res.Content, &content)
		if res.OriginalFile != nil {
			b.length[strings.ToLower(e.Path)] = lines(*res.OriginalFile)
			e.Generated = generated(*res.OriginalFile)
		} else if res.Type == "create" {
			b.length[strings.ToLower(e.Path)] = 0
		}
		setPatch(b, e, res.StructuredPatch)
		if e.Text == "Write" {
			e.After = lines(content)
			b.length[strings.ToLower(e.Path)] = e.After
			e.Generated = e.Generated || generated(content)
		}
	}
}

func setPatch(b *builder, e *Event, hunks []hunk) {
	var all []string
	for _, h := range hunks {
		all = append(all, h.Lines...)
	}
	var delta int
	e.Removed, e.Added, delta = changed(all)
	b.setLength(e, delta)
}

// LastSaid returns the newest message of a Claude agent. It reads just the end of
// the file, because it runs before every tool call.
func LastSaid(path string, subagent bool) string {
	lines := lastLines(path, 64<<10)
	for i := len(lines) - 1; i >= 0; i-- {
		if !bytes.Contains(lines[i], assistantB) {
			continue
		}
		var r claudeRecord
		var blocks []claudeBlock
		if json.Unmarshal(lines[i], &r) != nil || r.IsSidechain != subagent || json.Unmarshal(r.Message.Content, &blocks) != nil {
			continue
		}
		for _, c := range blocks {
			if c.Type == "text" {
				return c.Text
			}
		}
	}
	return ""
}

func lastLines(path string, max int64) [][]byte {
	h, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer h.Close()
	if i, err := h.Stat(); err == nil && i.Size() > max {
		if _, err := h.Seek(-max, io.SeekEnd); err != nil {
			return nil
		}
	}
	b, _ := io.ReadAll(h)
	return bytes.Split(b, []byte("\n"))
}
