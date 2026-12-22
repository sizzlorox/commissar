package hook

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/sizzlorox/commissar/internal/detect"
)

// Agents change files with edit tools, patches and scripts, and only some of those
// leave a diff behind. So the length of every big code file that a call names is
// noted before the call, and compared with the file itself when the turn ends.

const (
	// bigFile is the length at which a code file shouldn't grow any further.
	bigFile = 400
	// bigGrowth is how many lines a turn may still add to one.
	bigGrowth = 10
)

var pathRe = regexp.MustCompile(`[\w.~:/\\@+-]+\.\w{1,6}\b`)

func (c Config) sizesFile(session string) string {
	return filepath.Join(c.Home, ".commissar", "state", filepath.Base(c.logFile(session, ".sizes")))
}

func (c Config) noteSizes(r request, in toolInput) {
	text := in.Command + in.Cmd
	if text == "" {
		text = in.FilePath
	}
	names := []string{text}
	if in.FilePath == "" {
		names = pathRe.FindAllString(text, 200)
	}
	seen, notes := map[string]bool{}, ""
	for _, p := range names {
		if !filepath.IsAbs(p) {
			p = filepath.Join(r.Cwd, p)
		}
		if seen[p] || !detect.IsCode(p) {
			continue
		}
		seen[p] = true
		// The limit is 400 lines, so a tiny file can't be over it.
		if i, err := os.Stat(p); err != nil || i.IsDir() || i.Size() < bigFile || i.Size() > 5<<20 {
			continue
		}
		if n := lineCount(p); n > bigFile {
			notes += fmt.Sprintf("%d\t%s\n", n, p)
		}
	}
	if notes == "" {
		return
	}
	f := c.sizesFile(r.SessionID)
	_ = os.MkdirAll(filepath.Dir(f), 0o700)
	// Appending keeps parallel calls from losing each other's notes.
	if h, err := os.OpenFile(f, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		_, _ = h.WriteString(notes)
		_ = h.Close()
	}
}

// grown lists big code files that this turn made bigger, and forgets the notes.
func (c Config) grown(session string) (out []string) {
	f := c.sizesFile(session)
	b, err := os.ReadFile(f)
	if err != nil {
		return nil
	}
	_ = os.Remove(f)
	first := map[string]int{}
	for _, l := range strings.Split(string(b), "\n") {
		var n int
		size, p, ok := strings.Cut(l, "\t")
		if _, err := fmt.Sscan(size, &n); !ok || err != nil {
			continue
		}
		if _, dup := first[p]; !dup {
			first[p] = n
		}
	}
	for p, n := range first {
		if now := lineCount(p); now >= n+bigGrowth {
			out = append(out, bigNote(p, now))
		}
	}
	sort.Strings(out)
	return out
}

func lineCount(path string) int {
	b, _ := os.ReadFile(path)
	return strings.Count(string(b), "\n")
}

func bigNote(path string, n int) string {
	return fmt.Sprintf("Avoid god files: %s already has %d lines and you added more. Move the new code to its own file.", filepath.Base(path), n)
}
