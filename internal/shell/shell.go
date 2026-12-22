// Package shell finds which programs a command line would run. It parses text
// and never executes anything.
package shell

import (
	"path"
	"regexp"
	"strconv"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// Call is one program invocation with wrappers such as timeout or npx removed.
type Call struct {
	Name    string // lower-case base name without .exe
	Args    []string
	WriteTo []string // redirect targets
	Piped   bool     // stdout feeds another program
}

// Copies is one command started in the background several times.
type Copies struct {
	Command string
	N       int
	Varies  bool // arguments differ between copies, so it may be useful work
}

type Program struct {
	Calls    []Call
	Spinners []string // endless loops that do nothing but burn CPU
	Copies   []Copies
}

func (p *Program) merge(q Program) {
	p.Calls = append(p.Calls, q.Calls...)
	p.Spinners = append(p.Spinners, q.Spinners...)
	p.Copies = append(p.Copies, q.Copies...)
}

func Parse(src string, powershell bool) (Program, error) {
	if powershell {
		return parsePowerShell(src), nil
	}
	return parseBash(src)
}

type walker struct {
	Program
	src string
}

func parseBash(src string) (Program, error) {
	f, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(src), "")
	if err != nil {
		return Program{}, err
	}
	w := &walker{src: src}
	w.stmts(f.Stmts, false)
	return w.Program, nil
}

func (w *walker) text(n syntax.Node) string {
	return w.src[n.Pos().Offset():min(int(n.End().Offset()), len(w.src))]
}

func (w *walker) stmts(list []*syntax.Stmt, piped bool) {
	same := map[string]int{}
	for _, s := range list {
		if s.Background && s.Cmd != nil && w.works(s) {
			same[w.text(s.Cmd)]++
		}
		w.stmt(s, piped)
	}
	for c, n := range same {
		if n > 1 {
			w.Copies = append(w.Copies, Copies{Command: c, N: n})
		}
	}
}

func (w *walker) stmt(s *syntax.Stmt, piped bool) {
	if s == nil {
		return
	}
	var out []string
	for _, r := range s.Redirs {
		if r.Word == nil {
			continue
		}
		w.nested(r.Word)
		switch r.Op {
		case syntax.RdrOut, syntax.AppOut, syntax.RdrAll, syntax.AppAll, syntax.RdrClob:
			out = append(out, word(r.Word))
		}
	}
	switch c := s.Cmd.(type) {
	case nil:
		w.Calls = append(w.Calls, Call{Name: ":", WriteTo: out})
	case *syntax.CallExpr:
		for _, a := range c.Assigns {
			if a.Value != nil {
				w.nested(a.Value)
			}
		}
		var args []string
		for _, a := range c.Args {
			w.nested(a)
			args = append(args, word(a))
		}
		if len(args) > 0 {
			w.merge(resolve(args, out, piped))
		}
	case *syntax.BinaryCmd:
		pipe := c.Op == syntax.Pipe || c.Op == syntax.PipeAll
		w.stmt(c.X, pipe || piped)
		w.stmt(c.Y, piped)
	case *syntax.Subshell:
		w.stmts(c.Stmts, piped)
	case *syntax.Block:
		w.stmts(c.Stmts, piped)
	case *syntax.IfClause:
		for i := c; i != nil; i = i.Else {
			w.stmts(i.Cond, piped)
			w.stmts(i.Then, piped)
		}
	case *syntax.CaseClause:
		for _, i := range c.Items {
			w.stmts(i.Stmts, piped)
		}
	case *syntax.TimeClause:
		w.stmt(c.Stmt, piped)
	case *syntax.FuncDecl:
		w.stmt(c.Body, piped)
	case *syntax.WhileClause:
		w.stmts(c.Cond, piped)
		w.endless(c, endlessCond(w.text(c.Cond[0]), c.Until), c.Do)
		w.stmts(c.Do, piped)
	case *syntax.ForClause:
		n, name := 0, ""
		switch l := c.Loop.(type) {
		case *syntax.WordIter:
			name = l.Name.Value
			for _, i := range l.Items {
				w.nested(i)
				n += items(w.text(i))
			}
		case *syntax.CStyleLoop:
			if l.Cond == nil {
				w.endless(c, true, c.Do)
			} else if m := cLoopRe.FindStringSubmatch(w.text(l)); m != nil {
				name = m[1]
				n, _ = strconv.Atoi(m[2])
			}
		}
		for _, d := range c.Do {
			if n > 1 && d.Background && w.works(d) {
				body := w.text(d.Cmd)
				w.Copies = append(w.Copies, Copies{Command: body, N: n, Varies: name != "" && usesVar(body, name)})
			}
		}
		w.stmts(c.Do, piped)
	}
}

var (
	positionalRe = regexp.MustCompile(`\$\{?[1-9]`)
	cLoopRe      = regexp.MustCompile(`(\w+)\s*=\s*\d+\s*;\s*\w+\s*<=?\s*(\d+)`)
	braceRe      = regexp.MustCompile(`^\{(\d+)\.\.(\d+)\}$`)
	seqRe        = regexp.MustCompile("^(?:\\$\\(|`)seq (?:(\\d+) )?(\\d+)(?:\\)|`)$")
)

// items counts the values one loop word expands to; unknown expansions count as 1.
func items(s string) int {
	for _, re := range []*regexp.Regexp{braceRe, seqRe} {
		if m := re.FindStringSubmatch(s); m != nil {
			from, _ := strconv.Atoi(m[1])
			to, _ := strconv.Atoi(m[2])
			if m[1] == "" {
				from = 1
			}
			return max(to-from+1, 0)
		}
	}
	return 1
}

// usesVar also counts $1, $2 and so on, which `set --` changes on each pass.
func usesVar(body, name string) bool {
	return positionalRe.MatchString(body) || regexp.MustCompile(`\$\{?`+regexp.QuoteMeta(name)+`\b`).MatchString(body)
}

func endlessCond(cond string, until bool) bool {
	cond = strings.TrimRight(strings.TrimSpace(cond), "; ")
	if until {
		return cond == "false"
	}
	return cond == "true" || cond == ":" || cond == "[ 1 ]" || cond == "((1))" || cond == "(( 1 ))"
}

// idle programs neither pause a loop nor do real work.
var idle = map[string]bool{":": true, "true": true, "false": true, "echo": true, "printf": true, "let": true, "test": true, "[": true}

// pauses end or slow a loop.
var pauses = map[string]bool{"sleep": true, "wait": true, "read": true, "break": true, "exit": true, "return": true,
	"start-sleep": true, "wait-job": true, "wait-process": true, "wait-event": true, "read-host": true}

func (w *walker) calls(list []*syntax.Stmt) []Call {
	in := &walker{src: w.src}
	for _, s := range list {
		in.stmt(s, false)
	}
	return in.Calls
}

// works reports whether a background statement runs something other than a pause.
func (w *walker) works(s *syntax.Stmt) bool {
	for _, c := range w.calls([]*syntax.Stmt{{Cmd: s.Cmd, Redirs: s.Redirs}}) {
		if !idle[c.Name] && !pauses[c.Name] {
			return true
		}
	}
	return false
}

func (w *walker) endless(n syntax.Node, endless bool, body []*syntax.Stmt) {
	if endless {
		w.classifyLoop(w.text(n), w.calls(body))
	}
}

func (p *Program) classifyLoop(text string, body []Call) {
	for _, c := range body {
		if pauses[c.Name] || !idle[c.Name] {
			return
		}
	}
	p.Spinners = append(p.Spinners, text)
}

// nested handles $(...) and <(...) inside a word.
func (w *walker) nested(n *syntax.Word) {
	syntax.Walk(n, func(x syntax.Node) bool {
		switch s := x.(type) {
		case *syntax.CmdSubst:
			w.stmts(s.Stmts, true)
			return false
		case *syntax.ProcSubst:
			w.stmts(s.Stmts, true)
			return false
		}
		return true
	})
}

// word renders a shell word with quotes removed; expansions stay as written.
func word(n *syntax.Word) string {
	var b strings.Builder
	var part func(syntax.WordPart)
	part = func(p syntax.WordPart) {
		switch x := p.(type) {
		case *syntax.Lit:
			b.WriteString(strings.ReplaceAll(x.Value, `\`, ``))
		case *syntax.SglQuoted:
			b.WriteString(x.Value)
		case *syntax.DblQuoted:
			for _, q := range x.Parts {
				if l, ok := q.(*syntax.Lit); ok {
					b.WriteString(l.Value)
				} else {
					part(q)
				}
			}
		case *syntax.ParamExp:
			if x.Param != nil {
				b.WriteString("$" + x.Param.Value)
			}
		default:
			b.WriteString("$?")
		}
	}
	for _, p := range n.Parts {
		part(p)
	}
	return b.String()
}

func base(s string) string {
	s = strings.ToLower(path.Base(strings.ReplaceAll(s, `\`, "/")))
	for _, ext := range []string{".exe", ".cmd", ".ps1", ".bat"} {
		s = strings.TrimSuffix(s, ext)
	}
	return s
}

// wrappers run the program named in their arguments. The value lists their
// flags that take a value.
var wrappers = map[string]string{
	"sudo": "-u -g", "nohup": "", "timeout": "-s -k --signal --kill-after", "env": "-u", "nice": "-n", "exec": "",
	"command": "", "npx": "-p --package", "bunx": "", "rtk": "", "xargs": "-n -P -I -L -d -a", "winpty": "",
	"stdbuf": "", "setsid": "", "uvx": "",
}

var assignRe = regexp.MustCompile(`^\w+=`)

// resolve strips wrappers and opens `bash -c` style strings.
func resolve(args, out []string, piped bool) Program {
	if len(args) == 0 {
		return Program{}
	}
	if n := base(args[0]); n == "start-process" || n == "saps" {
		// Its first plain argument is the program; the rest hold that program's
		// arguments, often as one string.
		for i, a := range args[1:] {
			if !strings.HasPrefix(a, "-") {
				inner := append([]string{a}, strings.Fields(strings.Join(args[i+2:], " "))...)
				return resolve(inner, out, piped)
			}
		}
	}
	for len(args) > 0 {
		name := base(args[0])
		if (name == "command") && len(args) > 1 && strings.HasPrefix(args[1], "-") {
			break // command -v only looks a program up
		}
		valued, ok := wrappers[name]
		if !ok {
			break
		}
		rest := args[1:]
		for len(rest) > 0 {
			a := rest[0]
			switch {
			case strings.HasPrefix(a, "-"):
				rest = rest[1:]
				if len(rest) > 0 && valued != "" && strings.Contains(" "+valued+" ", " "+a+" ") {
					rest = rest[1:]
				}
				continue
			case name == "env" && assignRe.MatchString(a),
				name == "rtk" && a == "proxy":
				rest = rest[1:]
				continue
			}
			break
		}
		if name == "timeout" && len(rest) > 0 {
			rest = rest[1:]
		}
		if len(rest) == 0 {
			break
		}
		args = rest
	}
	name := base(args[0])
	if len(args) > 2 {
		for i, a := range args[1 : len(args)-1] {
			flag := strings.ToLower(a)
			script := strings.Join(args[i+2:], " ")
			switch {
			case (name == "bash" || name == "sh" || name == "zsh") && (flag == "-c" || flag == "-lc"):
				if p, err := parseBash(args[i+2]); err == nil {
					return p
				}
			case (name == "powershell" || name == "pwsh") && (flag == "-command" || flag == "-c"):
				return parsePowerShell(script)
			}
		}
	}
	if (name == "python" || name == "python3" || name == "py") && len(args) > 2 && args[1] == "-m" {
		name, args = base(args[2]), args[2:]
	}
	return Program{Calls: []Call{{Name: name, Args: args[1:], WriteTo: out, Piped: piped}}}
}
