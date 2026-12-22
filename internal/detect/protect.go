package detect

import (
	"path"
	"regexp"
	"strings"

	"github.com/sizzlorox/commissar/internal/shell"
)

// Guard knows which files are protected for one user.
type Guard struct {
	Home, Cwd    string
	Constitution string // may be empty when none is configured
}

var (
	driveRe    = regexp.MustCompile(`^/(?:mnt/)?([a-z])/`)
	homeVarRe  = regexp.MustCompile(`^(?:~|\$\{?home\}?|\$\{?env:userprofile\}?|\$\{?userprofile\}?|\$\{?env:home\}?|%userprofile%)(/|$)`)
	slashesRe  = regexp.MustCompile(`[\\/]+`)
	absoluteRe = regexp.MustCompile(`^(?:/|[a-z]:/|\$|%)`)
)

// clean gives every spelling of a path on this machine one form.
func (g Guard) clean(p string) string {
	norm := func(s string) string {
		return driveRe.ReplaceAllString(slashesRe.ReplaceAllString(strings.ToLower(strings.Trim(s, `"' `)), "/"), "$1:/")
	}
	home := strings.ReplaceAll(norm(g.Home), "$", "$$")
	p = homeVarRe.ReplaceAllString(norm(p), home+"$1")
	if !absoluteRe.MatchString(p) {
		p = norm(homeVarRe.ReplaceAllString(norm(g.Cwd), home+"$1")) + "/" + p
	}
	return path.Clean(p)
}

// protected lists the constitution, its Codex copy, the file that loads it into
// Claude, and commissar's own folder.
func (g Guard) protected() []string {
	out := []string{g.clean("~/.commissar"), g.clean("~/.codex/AGENTS.md"), g.clean("~/.claude/CLAUDE.md")}
	if g.Constitution != "" {
		out = append(out, g.clean(g.Constitution))
	}
	return out
}

// Protected reports whether a path is a protected file.
func (g Guard) Protected(p string) bool {
	if p == "" {
		return false
	}
	p = g.clean(p)
	for _, f := range g.protected() {
		if p == f {
			return true
		}
	}
	return strings.HasPrefix(p, g.clean("~/.commissar")+"/")
}

// holds reports whether a folder contains a protected file.
func (g Guard) holds(dir string) bool {
	dir = strings.TrimSuffix(g.clean(dir), "/") + "/"
	for _, f := range g.protected() {
		if strings.HasPrefix(f, dir) {
			return true
		}
	}
	return false
}

// mentions reports whether text names a protected file in any spelling.
func (g Guard) mentions(text string) bool {
	text = slashesRe.ReplaceAllString(strings.ToLower(text), "/")
	home := g.clean("~") + "/"
	for _, f := range g.protected() {
		if strings.Contains(text, strings.TrimPrefix(f, home)) {
			return true
		}
	}
	return false
}

var (
	writeRe = regexp.MustCompile(`(?i)\.write|write_?(?:text|file|all|bytes)|open\([^)]*,\s*(?:mode\s*=\s*)?['"][wax]|unlink|\bremove\(|rename|shutil|truncate`)
	scripts = map[string]bool{"python": true, "python3": true, "py": true, "node": true, "bun": true, "deno": true, "ruby": true, "perl": true, "php": true}
)

// Write explains how a command would change a protected file, or returns "".
func (g Guard) Write(text string, powershell bool) string {
	p, err := shell.Parse(text, powershell)
	if err != nil {
		if g.mentions(text) {
			return "unreadable command that names the constitution"
		}
		return ""
	}
	named := g.mentions(text)
	for _, c := range p.Calls {
		if (c.Name == "cd" || c.Name == "set-location" || c.Name == "pushd") && len(c.Args) > 0 {
			g.Cwd = g.clean(c.Args[len(c.Args)-1])
			continue
		}
		hit := func(a string) bool {
			return g.Protected(a) || named && strings.HasPrefix(a, "$") && !strings.Contains(a, "/")
		}
		for _, w := range c.WriteTo {
			if hit(w) {
				return "redirects into " + w
			}
		}
		if c.Name == "commissar" && len(c.Args) > 0 && ownVerbs[c.Args[0]] {
			return "changes commissar's own rules"
		}
		if scripts[c.Name] && named && writeRe.MatchString(text) {
			return c.Name + " script writes files and names the constitution"
		}
		for _, a := range writeTargets(c) {
			if hit(a) || removers[c.Name] && !strings.HasPrefix(a, "-") && g.holds(a) {
				return c.Name + " writes " + a
			}
		}
	}
	return ""
}

// ownVerbs are the commissar commands that only the user may run.
var ownVerbs = map[string]bool{"install": true, "uninstall": true, "approve": true, "pause": true, "resume": true}

// removers also take the files inside a folder with them.
var removers = map[string]bool{"rm": true, "mv": true, "remove-item": true, "move-item": true, "rename-item": true, "ri": true, "del": true}

func writeTargets(c shell.Call) []string {
	args := " " + strings.Join(c.Args, " ")
	switch c.Name {
	case "tee", "rm", "mv", "ln", "truncate", "set-content", "add-content", "out-file", "clear-content", "remove-item", "move-item", "rename-item", "new-item", "sc", "ac", "ri", "del":
		return c.Args
	case "sed", "perl":
		if strings.Contains(args, " -i") || strings.Contains(args, " --in-place") || strings.Contains(args, " -pi") {
			return c.Args
		}
	case "cp", "copy-item", "install", "copy", "cpi":
		for i, a := range c.Args {
			if strings.EqualFold(a, "-destination") && i+1 < len(c.Args) {
				return c.Args[i+1 : i+2]
			}
		}
		if len(c.Args) > 0 {
			return c.Args[len(c.Args)-1:]
		}
	}
	return nil
}

// Same reports whether two spellings name one file.
func (g Guard) Same(a, b string) bool { return a != "" && g.clean(a) == g.clean(b) }
