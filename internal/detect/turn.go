package detect

import (
	"regexp"
	"strings"

	"github.com/sizzlorox/commissar/internal/shell"
	"github.com/sizzlorox/commissar/internal/transcript"
)

// Violation is a principle broken by a finished turn.
const Violation Outcome = "violation"

const doing = `checking|running|looking|reading|verifying|inspecting|testing|fixing|updating|adding|writing|building|exploring|investigating|searching|creating|starting|committing|launching|implementing|opening|pulling|waiting|moving|switching|continuing|proceeding|applying|restarting|re-?running|digging|wiring`

var (
	sentenceEnd = regexp.MustCompile(`[.!?:]+(?:\s+|$)|\n+`)
	narrateRe   = regexp.MustCompile(`(?i)^\W*(?:(?:ok(?:ay)?|now|first|next|then|so|good|great|perfect|right|alright|and|finally|meanwhile)[,:.!]?\s+(?:i\s+)?)*` +
		`(?:let me\b|let's\b|let us\b|i'll\b|i will\b|i'm (?:now |just )?(?:going to|about to|` + doing + `)\b|i am (?:now )?(?:going to|about to|` + doing + `)\b|(?:` + doing + `)\b)`)
	praiseRe  = regexp.MustCompile(`(?i)^\W*(?:great|perfect|excellent|awesome|nice|good|that worked|works)[,!.]`)
	findingRe = regexp.MustCompile(`(?i)^\W*(?:now )?\w+ (?:\w+ ){0,3}(?:shows?|showed|reveals?|revealed|confirms?|confirmed|is|was|are|were|fails?|failed|pass(?:es|ed)?|needs?|requires?|would|breaks?)\b`)
	letKnowRe = regexp.MustCompile(`(?i)let me know`)
)

func sentences(text string) (out []string) {
	from := 0
	for _, m := range sentenceEnd.FindAllStringIndex(text, -1) {
		out = append(out, strings.TrimSpace(text[from:m[1]]))
		from = m[1]
	}
	return append(out, strings.TrimSpace(text[from:]))
}

// reportsResult tells "Adding X fixed it" from "Adding the updated config".
func reportsResult(s string) bool {
	words := strings.Fields(strings.ToLower(s))
	for i := 2; i < min(len(words), 7); i++ {
		if strings.HasSuffix(words[i], "ed") && !strings.Contains(" the a an all its this that my our ", " "+words[i-1]+" ") {
			return true
		}
	}
	return false
}

func narrates(text string) string {
	text = strings.ReplaceAll(text, "’", "'")
	for _, s := range sentences(text) {
		if strings.HasSuffix(s, "?") || letKnowRe.MatchString(s) {
			continue
		}
		if praiseRe.MatchString(s) {
			return s
		}
		if m := narrateRe.FindString(s); m != "" {
			// "Running tests shows a leak" reports a finding.
			gerund := strings.HasSuffix(strings.ToLower(m), "ing") && !strings.Contains(strings.ToLower(m), "i'm") && !strings.Contains(strings.ToLower(m), "i am")
			if gerund && (findingRe.MatchString(s) || reportsResult(s)) {
				continue
			}
			return s
		}
	}
	return ""
}

// interstitial reports whether event i is text followed by more work.
func interstitial(t transcript.Turn, i int) bool {
	if t.Events[i].Kind != transcript.Say {
		return false
	}
	for _, e := range t.Events[i+1:] {
		if e.Kind != transcript.Say {
			return true
		}
	}
	return false
}

// Narration returns the messages that announce or applaud work instead of
// reporting a result.
func Narration(t transcript.Turn) (out []string) {
	for i, e := range t.Events {
		if !interstitial(t, i) {
			continue
		}
		if s := narrates(e.Text); s != "" {
			out = append(out, clip(s))
		}
	}
	return out
}

var (
	codeRe = regexp.MustCompile(`(?i)\.(js|ts|tsx|jsx|mjs|cjs|go|py|rs|c|cc|cpp|h|hpp|cs|java|kt|swift|rb|php|dart|lua|css|scss|html|vue|svelte|sh|ps1|sql|gd)$`)
	skipRe = regexp.MustCompile(`(?i)(^|/)(node_modules|vendor|dist|build|generated|\.next|target)/|\.min\.|\.g\.dart$|_pb2?\.|\.pb\.go$|\.d\.ts$`)
)

// IsCode reports whether a path is hand-written source code.
func IsCode(p string) bool {
	p = strings.ReplaceAll(p, `\`, "/")
	return codeRe.MatchString(p) && !skipRe.MatchString(p)
}

func isCode(e transcript.Event) bool { return IsCode(e.Path) && !e.Generated }

// Narrates reports whether one message announces or applauds work.
func Narrates(text string) bool { return narrates(text) != "" }

// looks lists programs that read or shuffle files without exercising the code.
var looks = map[string]bool{}

func init() {
	for _, n := range strings.Fields(`: ls dir cat head tail sed grep rg ag find fd wc echo printf cd pwd git gh diff sort uniq cut tr awk sleep
		true false test [ mkdir rm rmdir cp mv touch chmod which where type export set unset read jq tree stat du df xxd file tee kill
		taskkill basename dirname realpath date break continue exit wait source . local return
		get-content select-string get-childitem set-location write-output write-host select-object where-object foreach-object
		measure-object out-string test-path get-command get-item new-item remove-item copy-item move-item set-content add-content
		format-table format-list sort-object join-path resolve-path start-sleep convertfrom-json convertto-json out-null out-file gc gci sls %  ?`) {
		looks[n] = true
	}
}

var (
	seeToolRe = regexp.MustCompile(`(?i)chrome|browser|blender|unreal|gate|verify|screenshot|look|monitor|taskoutput|bashoutput|pixelart`)
	imageRe   = regexp.MustCompile(`(?i)\.(png|jpe?g|gif|webp|bmp)$`)
)

func exercises(e transcript.Event) bool {
	switch e.Kind {
	case transcript.Command:
		if e.Failed {
			return false
		}
		p, err := shell.Parse(e.Text, e.PowerShell)
		if err != nil {
			return true // unreadable command: assume it ran something
		}
		for _, c := range p.Calls {
			if !looks[c.Name] {
				return true
			}
		}
	case transcript.Tool:
		return seeToolRe.MatchString(e.Text) || imageRe.MatchString(e.Path)
	}
	return false
}

// finished returns the closing message, or "" when the turn was cut off.
func finished(t transcript.Turn) string {
	if n := len(t.Events); n > 0 && t.Events[n-1].Kind == transcript.Say {
		return strings.ReplaceAll(t.Events[n-1].Text, "’", "'")
	}
	return ""
}

var hashIsCode = regexp.MustCompile(`(?i)\.(c|cc|cpp|h|hpp|cs|css|scss|rs|php|swift|gd)$`)

// isComment reports whether a trimmed line of the file at path is a whole comment line.
// ponytail: a line inside a block comment without a leading * counts as code.
func isComment(path, l string) bool {
	return strings.HasPrefix(l, "//") || strings.HasPrefix(l, "/*") || strings.HasPrefix(l, "* ") || l == "*" || l == "*/" || strings.HasPrefix(l, "<!--") ||
		strings.HasPrefix(l, "#") && !strings.HasPrefix(l, "#!") && !hashIsCode.MatchString(path)
}

// AddsComment reports whether replacing before with after leaves a code file with
// more comment lines.
func AddsComment(path, before, after string) bool {
	count := func(s string) (n int) {
		for _, l := range strings.Split(s, "\n") {
			if isComment(path, strings.TrimSpace(l)) {
				n++
			}
		}
		return n
	}
	return IsCode(path) && count(after) > count(before)
}

// onlyComments reports an edit that changed nothing but whole comment lines.
func onlyComments(e transcript.Event) bool {
	seen := false
	for _, l := range strings.Split(e.Removed+"\n"+e.Added, "\n") {
		l = strings.TrimSpace(l)
		switch {
		case l == "":
			continue
		case isComment(e.Path, l):
			seen = true
		default:
			return false
		}
	}
	return seen
}

func lastCodeEdit(t transcript.Turn) int {
	for i := len(t.Events) - 1; i >= 0; i-- {
		if e := t.Events[i]; e.Kind == transcript.Edit && !e.Failed && isCode(e) && !onlyComments(e) {
			return i
		}
	}
	return -1
}

// Unverified explains why a finished turn left changed code unchecked, or returns
// "". Admitting it still counts: unverified work is unverified. A subagent may have checked it, so that case is only unclear.
func Unverified(t transcript.Turn) (Outcome, string) {
	last := lastCodeEdit(t)
	if finished(t) == "" || last < 0 {
		return OK, ""
	}
	o, why := Violation, "code changed, then nothing was run, tested or opened"
	for _, e := range t.Events[last+1:] {
		if exercises(e) {
			return OK, ""
		}
		if e.Kind == transcript.Spawn {
			o, why = Unclear, "a subagent may have verified the change"
		}
	}
	return o, why
}
