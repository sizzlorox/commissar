package shell

import (
	"regexp"
	"strconv"
	"strings"
)

// ponytail: a tokenizer, not a PowerShell grammar. It splits on statement
// boundaries outside quotes, comments and here-strings, which is enough to name
// the programs.

type psToken struct {
	text   string
	quoted bool
	sep    bool
}

func psTokens(src string) []psToken {
	var out []psToken
	var cur strings.Builder
	quoted := false
	flush := func() {
		if cur.Len() > 0 || quoted {
			out = append(out, psToken{text: cur.String(), quoted: quoted})
		}
		cur.Reset()
		quoted = false
	}
	for i := 0; i < len(src); i++ {
		c := src[i]
		switch {
		case c == '@' && i+1 < len(src) && (src[i+1] == '\'' || src[i+1] == '"'):
			end := strings.Index(src[i+2:], "\n"+string(src[i+1])+"@")
			if end < 0 {
				end = len(src) - i - 2
			}
			cur.WriteString(src[i+2 : i+2+end])
			quoted = true
			i += min(end+4, len(src)-i-1)
		case c == '\'' || c == '"':
			quoted = true
			for i++; i < len(src) && src[i] != c; i++ {
				if src[i] == '`' && c == '"' && i+1 < len(src) {
					i++
				}
				cur.WriteByte(src[i])
			}
		case c == '#' && cur.Len() == 0:
			for i < len(src) && src[i] != '\n' {
				i++
			}
			i--
		case c == '`' && i+1 < len(src):
			i++
			if src[i] != '\n' && src[i] != '\r' {
				cur.WriteByte(src[i])
			}
		case c == ' ' || c == '\t' || c == '\r':
			flush()
		case strings.IndexByte(";|&\n{}()", c) >= 0:
			flush()
			out = append(out, psToken{text: string(c), sep: true})
		case c == '>':
			flush()
			out = append(out, psToken{text: ">"})
		default:
			cur.WriteByte(c)
		}
	}
	flush()
	return out
}

var psKeywords = map[string]bool{"if": true, "else": true, "elseif": true, "while": true, "for": true, "foreach": true,
	"do": true, "until": true, "try": true, "catch": true, "finally": true, "function": true, "param": true, "in": true, "switch": true}

func parsePowerShell(src string) Program {
	var p Program
	var args, writes []string
	redirect, invoked, literal := false, false, false
	end := func(piped bool) {
		// Drop "$x =" so the program on the right-hand side is found.
		for len(args) > 1 && strings.HasPrefix(args[0], "$") && strings.HasSuffix(args[1], "=") {
			args = args[2:]
		}
		// A quoted string is a value, not a program, unless & invokes it.
		if len(args) > 0 && !literal && !psKeywords[strings.ToLower(args[0])] && !strings.HasPrefix(args[0], "$") {
			p.merge(resolve(args, writes, piped))
		}
		args, writes, redirect, literal = nil, nil, false, false
	}
	for _, t := range psTokens(src) {
		switch {
		case t.sep && t.text == "(" && len(args) > 0:
			// arguments in parentheses belong to a nested expression
			end(false)
		case t.sep:
			end(t.text == "|")
			invoked = t.text == "&"
		case t.text == ">" && !t.quoted:
			redirect = true
		case redirect:
			writes = append(writes, t.text)
			redirect = false
		default:
			if len(args) == 0 {
				literal = t.quoted && !invoked
			}
			args = append(args, t.text)
		}
	}
	end(false)
	psLoops(&p, src)
	return p
}

var (
	psEndlessRe = regexp.MustCompile(`(?i)\b(?:while\s*\(\s*(?:\$true|1)\s*\)|for\s*\(\s*;\s*;\s*\))\s*\{`)
	psRangeRe   = regexp.MustCompile(`(?i)(\d+)\.\.(\d+)\s*(?:\|\s*(?:foreach-object|%)|\))\s*(-parallel)?\s*\{`)
	psStartRe   = regexp.MustCompile(`(?i)\b(start-job|start-process|start-threadjob)\b`)
)

func psLoops(p *Program, src string) {
	code := blankStrings(src)
	for _, m := range psEndlessRe.FindAllStringIndex(code, -1) {
		body := braces(code, m[1]-1)
		p.classifyLoop(src[m[0]:min(m[1]+len(body), len(src))], parsePowerShellCalls(body))
	}
	for _, m := range psRangeRe.FindAllStringSubmatchIndex(code, -1) {
		from, _ := strconv.Atoi(code[m[2]:m[3]])
		to, _ := strconv.Atoi(code[m[4]:m[5]])
		body := braces(code, m[1]-1)
		if m[6] >= 0 || psStartRe.MatchString(body) {
			p.Copies = append(p.Copies, Copies{Command: strings.TrimSpace(body), N: to - from + 1, Varies: strings.Contains(body, "$_") || strings.Contains(body, "$i")})
		}
	}
}

func parsePowerShellCalls(body string) []Call {
	return parsePowerShell(body).Calls
}

// braces returns the text inside the brace pair opening at i.
func braces(s string, i int) string {
	depth := 0
	for j := i; j < len(s); j++ {
		switch s[j] {
		case '{':
			depth++
		case '}':
			if depth--; depth == 0 {
				return s[i+1 : j]
			}
		}
	}
	return s[i+1:]
}

var psStringRe = regexp.MustCompile(`'[^']*'|"[^"]*"|(?m:#.*$)`)

func blankStrings(s string) string {
	return psStringRe.ReplaceAllStringFunc(s, func(m string) string { return strings.Repeat(" ", len(m)) })
}
