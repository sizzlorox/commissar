// Package transcript reads Claude Code and Codex session files into one shape.
// It only reads text; nothing found in a transcript is ever executed.
package transcript

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
)

type Kind int

const (
	Say     Kind = iota // text shown to the user
	Command             // shell command
	Edit                // one file changed
	Spawn               // subagent started
	Tool                // any other tool call
)

type Event struct {
	Kind Kind
	Time time.Time
	Cwd  string
	Text string // message, command, subagent prompt or tool name

	Failed     bool // rejected or errored before it took effect
	PowerShell bool
	ExitKnown  bool
	Exit       int
	HidFailure bool   // the CLI itself noticed a failing test behind exit 0
	Output     string // tail of the output

	Path           string
	Before, After  int // file length in lines, -1 when not recoverable
	Removed, Added string
	Generated      bool

	Inherits bool // forked subagent: already has the parent's context
}

type Turn struct {
	Model  string
	Prompt string
	Time   time.Time
	Events []Event
}

type Session struct {
	ID, CLI   string
	Automated bool
	Subagent  bool
	Turns     []Turn
}

// builder collects turns; events stay pointers until done so that a tool result
// can complete an event created earlier.
type builder struct {
	turns  []*Turn
	events [][]*Event
	length map[string]int // last known line count per file
}

func newBuilder() *builder {
	return &builder{length: map[string]int{}}
}

func (b *builder) start(prompt string, at time.Time) {
	b.turns = append(b.turns, &Turn{Prompt: prompt, Time: at})
	b.events = append(b.events, nil)
}

func (b *builder) add(e *Event) *Event {
	if len(b.turns) == 0 {
		b.start("", e.Time)
	}
	n := len(b.events) - 1
	b.events[n] = append(b.events[n], e)
	return e
}

func (b *builder) insertBefore(target, e *Event) {
	for n := len(b.events) - 1; n >= 0; n-- {
		for i := len(b.events[n]) - 1; i >= 0; i-- {
			if b.events[n][i] == target {
				b.events[n] = append(b.events[n][:i], append([]*Event{e}, b.events[n][i:]...)...)
				return
			}
		}
	}
}

func (b *builder) model(m string) {
	if n := len(b.turns); n > 0 && b.turns[n-1].Model == "" && m != "" && m != "<synthetic>" {
		b.turns[n-1].Model = m
	}
}

func (b *builder) finish() []Turn {
	var out []Turn
	for i, t := range b.turns {
		if len(b.events[i]) == 0 {
			continue // no agent activity, so nothing to judge
		}
		for _, e := range b.events[i] {
			t.Events = append(t.Events, *e)
		}
		if t.Model == "" {
			t.Model = "unknown"
		}
		out = append(out, *t)
	}
	return out
}

// setLength fills Before/After from the last known length and a line delta.
func (b *builder) setLength(e *Event, delta int) {
	k := strings.ToLower(e.Path)
	e.Before, e.After = -1, -1
	if n, ok := b.length[k]; ok {
		e.Before, e.After = n, n+delta
		b.length[k] = e.After
	}
}

// tailBytes bounds the work on long sessions, which can reach hundreds of
// megabytes. Only the last turn is judged.
// ponytail: a turn longer than this is judged from its tail alone.
const tailBytes = 8 << 20

func eachLine(path string, f func([]byte) error) error {
	h, err := os.Open(path)
	if err != nil {
		return err
	}
	defer h.Close()
	if i, err := h.Stat(); err == nil && i.Size() > tailBytes {
		// The first line is cut in half here; the readers skip it as invalid JSON.
		if _, err := h.Seek(-tailBytes, io.SeekEnd); err != nil {
			return err
		}
	}
	r := bufio.NewReaderSize(h, 1<<20)
	var buf []byte
	for {
		part, err := r.ReadSlice('\n')
		buf = append(buf, part...)
		if err == bufio.ErrBufferFull {
			continue
		}
		if line := bytes.TrimSpace(buf); len(line) > 0 {
			if e := f(line); e != nil {
				return e
			}
		}
		buf = buf[:0]
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func lines(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n")
	if !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}

var colour = regexp.MustCompile("\x1b\\[[0-9;?]*[A-Za-z]")

func tail(s string, n int) string {
	if len(s) > 4*n { // long enough to keep n characters once colours are gone
		s = s[len(s)-4*n:]
	}
	s = colour.ReplaceAllString(s, "")
	if len(s) > n {
		return strings.ToValidUTF8(s[len(s)-n:], "")
	}
	return s
}

var generatedRe = regexp.MustCompile(`(?i)do not edit|@generated|auto-?generated`)

func generated(content string) bool {
	if len(content) > 600 {
		content = content[:600]
	}
	return generatedRe.MatchString(content)
}

// changed splits diff lines into removed and added text.
func changed(diff []string) (removed, added string, delta int) {
	var r, a []string
	for _, l := range diff {
		switch {
		case strings.HasPrefix(l, "-"):
			r = append(r, strings.TrimSpace(l[1:]))
		case strings.HasPrefix(l, "+"):
			a = append(a, strings.TrimSpace(l[1:]))
		}
	}
	return strings.Join(r, "\n"), strings.Join(a, "\n"), len(a) - len(r)
}
