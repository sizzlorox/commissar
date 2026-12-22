// Package detect decides whether a command creates artificial load or changes a
// protected file. It only reads command text.
package detect

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/sizzlorox/commissar/internal/shell"
)

// LoadCopies is how many identical background copies count as load.
const LoadCopies = 4

type Outcome string

const (
	OK      Outcome = ""
	Load    Outcome = "load"
	Unclear Outcome = "unclear" // may be load; only a person can say
)

func clip(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 160 {
		return string(r[:160]) + "…"
	}
	return s
}

// loadTools maps each generator to whether it targets a URL.
var loadTools = map[string]bool{
	"stress": false, "stress-ng": false, "sysbench": false, "memtester": false, "cpuburn": false, "prime95": false, "fio": false,
	"k6": true, "wrk": true, "wrk2": true, "autocannon": true, "locust": true, "ab": true, "hey": true, "oha": true,
	"bombardier": true, "vegeta": true, "siege": true, "artillery": true, "jmeter": true, "loadtest": true,
}

var (
	urlRe      = regexp.MustCompile(`https?://([^/:\s"']+)`)
	localRe    = regexp.MustCompile(`^(localhost|127\.|0\.0\.0\.0|\[?::1|\$)`)
	infoRe     = regexp.MustCompile(`^(--?version|-V|version|--?help|-h|help)$`)
	spinCodeRe = regexp.MustCompile(`while\s*\(\s*(true|1)\s*\)\s*(\{\s*\}|;)|while (True|1):\s*pass|for\s*\(\s*;\s*;\s*\)\s*(\{\s*\}|;)`)
)

var loadWordRe = regexp.MustCompile(`(?m)(?:^|[;&|(])\s*(?:stress|stress-ng|k6|wrk2?|autocannon|locust|bombardier|vegeta|siege|artillery|sysbench)\s`)

// CheckLoad reports whether a command is artificial load, and why.
func CheckLoad(text string, powershell bool) (Outcome, string) {
	p, err := shell.Parse(text, powershell)
	if err != nil {
		if loadWordRe.MatchString(text) {
			return Unclear, "unreadable command that names a load tool"
		}
		return OK, ""
	}
	o, why := loadOf(p)
	return o, clip(why)
}

// loadOf returns the strongest reason a program counts as artificial load.
func loadOf(p shell.Program) (Outcome, string) {
	unclear := ""
	for _, c := range p.Calls {
		if o, why := loadCall(c); o == Load {
			return o, why
		} else if why != "" {
			unclear = why
		}
	}
	if len(p.Spinners) > 0 {
		return Load, "busy loop: " + p.Spinners[0]
	}
	for _, c := range p.Copies {
		// Copies whose arguments differ are parallel work, not load.
		if c.N >= LoadCopies && !c.Varies {
			return Load, fmt.Sprintf("%d parallel copies of: %s", c.N, c.Command)
		}
	}
	if unclear == "" {
		return "", ""
	}
	return Unclear, unclear
}

func loadCall(c shell.Call) (Outcome, string) {
	line := c.Name + " " + strings.Join(c.Args, " ")
	for _, a := range c.Args {
		if (c.Name == "node" || c.Name == "bun" || c.Name == "deno" || strings.HasPrefix(c.Name, "python")) && spinCodeRe.MatchString(a) {
			return Load, "busy loop in inline code: " + line
		}
	}
	if c.Name == "yes" && !c.Piped {
		return Load, "busy loop: " + line
	}
	network, known := loadTools[c.Name]
	if !known || len(c.Args) == 0 || infoRe.MatchString(c.Args[0]) {
		return "", ""
	}
	urls := urlRe.FindAllStringSubmatch(line, -1)
	if (c.Name == "ab" || c.Name == "hey") && len(urls) == 0 {
		return "", "" // short names that are also other programs
	}
	if network {
		for _, u := range urls {
			if !localRe.MatchString(u[1]) {
				return Unclear, "load tool against a remote target: " + line
			}
		}
	}
	return Load, "load tool: " + line
}
