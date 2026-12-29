package hook

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/sizzlorox/commissar/internal/constitution"
	"github.com/sizzlorox/commissar/internal/detect"
	"github.com/sizzlorox/commissar/internal/transcript"
)

type event struct {
	request
	Name   string `json:"hook_event_name"`
	Agent  string `json:"agent_type"`
	Last   string `json:"last_assistant_message"`
	Again  bool   `json:"stop_hook_active"`
	Source string
}

func (c Config) mode() string {
	b, err := os.ReadFile(filepath.Join(c.Home, ".commissar", "mode"))
	if err != nil {
		return "on"
	}
	return strings.TrimSpace(string(b))
}

func readEvent(in io.Reader) (e event, err error) {
	if err = json.NewDecoder(in).Decode(&e); err != nil {
		err = errors.New("unreadable hook input")
	}
	return e, err
}

// Start answers SessionStart and SubagentStart: it hands over the constitution
// when the CLI doesn't load it by itself.
func Start(c Config, in io.Reader) ([]byte, error) {
	e, err := readEvent(in)
	if err != nil {
		return nil, err
	}
	if c.mode() == "off" {
		if e.Name != "SessionStart" {
			return nil, nil
		}
		return json.Marshal(map[string]string{"systemMessage": "commissar is paused, so nothing is being checked. Run `commissar resume` to turn it back on."})
	}
	if e.Source == "compact" {
		c.forget(e.SessionID)
	}
	conf, err := constitution.Load(c.Home)
	if err != nil {
		return nil, err
	}
	text, err := conf.Session(c.CLI, e.Agent)
	if err != nil || text == "" {
		return nil, err
	}
	return json.Marshal(map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": e.Name, "additionalContext": text}})
}

// Review answers Stop. It checks the finished turn against the constitution and
// sends the agent back once when the turn clearly broke a principle.
func Review(c Config, in io.Reader) ([]byte, error) {
	mode := c.mode()
	if mode == "off" {
		return nil, nil
	}
	e, err := readEvent(in)
	if err != nil {
		return nil, err
	}
	t, written, err := c.lastTurn(e)
	if err != nil || len(t.Events) == 0 {
		return nil, err
	}
	// The agent was already sent back in this turn: once is enough. What it did
	// after is left unreviewed, so the next stop judges it.
	if e.Again {
		c.log(e.request, verdict{decision: "turn", rule: "sent back and finished"}, mode)
		return nil, nil
	}
	t, fresh := c.unreviewed(e.SessionID, t, written)
	if !fresh {
		return nil, nil
	}
	c.log(e.request, verdict{decision: "turn", rule: "reviewed"}, mode)
	for range detect.Narration(t) {
		c.log(e.request, verdict{decision: string(detect.Violation), rule: "narration"}, mode)
	}
	var tell []string
	backup := ""
	if o, why := detect.Unverified(t); o != detect.OK {
		c.log(e.request, verdict{decision: string(o), rule: "verification"}, mode)
		if o == detect.Violation {
			backup = "Verification: " + why + ". Run the changed code or its tests now, and fix what fails."
		}
	}
	if mode == "log" || trivial(t) {
		return sendBack(tell, mode), nil
	}
	conf, err := constitution.Load(c.Home)
	if err != nil {
		return nil, err
	}
	text, err := conf.Text()
	if err != nil {
		return nil, err
	}
	model := conf.ReviewModel
	if model == "" && c.CLI == "claude" {
		model = constitution.DefaultReviewModel
	}
	breaches, err := c.judgeTurn(text, model, t)
	if err != nil {
		c.log(e.request, verdict{decision: "failed", rule: "review"}, mode)
		// The reviewer knows when the user said not to run anything; this check
		// doesn't, so it only speaks up in the reviewer's place.
		if backup != "" {
			tell = append(tell, backup)
		}
		if len(tell) == 0 {
			return json.Marshal(map[string]string{"systemMessage": "commissar: this turn wasn't reviewed: " + err.Error() + "."})
		}
	}
	for _, b := range breaches {
		c.log(e.request, verdict{decision: string(detect.Violation), rule: "principle"}, mode)
		tell = append(tell, fmt.Sprintf("%s: %s (about: %q)", strings.Trim(b.Principle, "*. "), b.Fix, b.Quote))
	}
	return sendBack(tell, mode), nil
}

// trivial turns did nothing and said little, so there is nothing to review.
func trivial(t transcript.Turn) bool {
	return len(t.Events) == 1 && t.Events[0].Kind == transcript.Say && len(t.Events[0].Text) < 200
}

func sendBack(tell []string, mode string) []byte {
	if len(tell) == 0 || mode == "log" {
		return nil
	}
	b, _ := json.Marshal(map[string]string{"decision": "block", "reason": "commissar checked this turn against the user's constitution. Put these right now, then finish. " +
		"If one is wrong or the user asked for it, say so in one line instead. Give your full final answer again.\n- " + strings.Join(tell, "\n- ")})
	return b
}

func (c Config) lastTurn(e event) (transcript.Turn, int, error) {
	if e.Transcript == "" {
		return transcript.Turn{}, 0, nil
	}
	read := transcript.ReadClaude
	if c.CLI == "codex" {
		read = transcript.ReadCodex
	}
	s, err := read(e.Transcript)
	if err != nil || len(s.Turns) == 0 {
		return transcript.Turn{}, 0, err
	}
	t := s.Turns[len(s.Turns)-1]
	written := len(t.Events)
	// The transcript can lag behind, so the closing message comes from the hook.
	if n := len(t.Events); e.Last != "" && (n == 0 || t.Events[n-1].Kind != transcript.Say) {
		t.Events = append(t.Events, transcript.Event{Kind: transcript.Say, Text: e.Last})
	}
	return t, written, nil
}

// reminders are notes for the agent while it works. They never stop a call, and
// each is given once per session.
func (c Config) reminders(r request) (out []string) {
	var in toolInput
	_ = json.Unmarshal(r.Input, &in)
	if r.Tool == "Edit" && strings.Count(in.New, "\n") > strings.Count(in.Old, "\n")+2 && detect.IsCode(in.FilePath) {
		if c.first(r.SessionID, "split") {
			c.log(r, verdict{decision: "reminded", rule: "split"}, "on")
			out = append(out, "Avoid god files: split code by domain, feature or responsibility, not by length. If what you're adding is a different one from what the file already holds, put it in its own file.")
		}
	}
	if (r.Tool == "Edit" || r.Tool == "Write") && detect.AddsComment(in.FilePath, in.Old, in.New+in.Content) && c.first(r.SessionID, "excuse") {
		c.log(r, verdict{decision: "reminded", rule: "excuse"}, "on")
		out = append(out, "No written excuses: if this comment justifies a workaround, fix the root cause instead. Keep comments only for what the code can't show.")
	}
	own := ownTranscript(r)
	if c.CLI == "claude" && own != "" && detect.Narrates(transcript.LastSaid(own, r.AgentID != "")) && c.first(r.SessionID, "narration"+r.AgentID) {
		c.log(r, verdict{decision: "reminded", rule: "narration"}, "on")
		out = append(out, "No narration: don't announce or comment on your steps. Work silently and write only results, findings, decisions and questions.")
	}
	return out
}

var agentIDRe = regexp.MustCompile(`^[\w-]+$`)

// ownTranscript is the calling agent's transcript. Inside a subagent the hook is
// given the main agent's path.
func ownTranscript(r request) string {
	if r.AgentID == "" || r.Transcript == "" {
		return r.Transcript
	}
	if !agentIDRe.MatchString(r.AgentID) {
		return ""
	}
	return filepath.Join(strings.TrimSuffix(r.Transcript, ".jsonl"), "subagents", "agent-"+strings.TrimPrefix(r.AgentID, "agent-")+".jsonl")
}

func remind(notes []string) []byte {
	if len(notes) == 0 {
		return nil
	}
	b, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": "PreToolUse",
		"additionalContext": "commissar, from the user's constitution:\n- " + strings.Join(notes, "\n- ")}})
	return b
}

// Stats counts log entries by rule and outcome.
func Stats(home string) (map[string]int, error) {
	files, err := filepath.Glob(filepath.Join(home, ".commissar", "log", "*.jsonl"))
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		for _, l := range strings.Split(string(b), "\n") {
			var r struct{ Rule, Outcome string }
			if json.Unmarshal([]byte(l), &r) == nil {
				out[r.Rule+" "+r.Outcome]++
			}
		}
	}
	return out, nil
}
