package detect

import (
	"testing"

	"github.com/sizzlorox/commissar/internal/transcript"
)

type ev = transcript.Event

func cmd(s string) ev     { return ev{Kind: transcript.Command, Text: s, ExitKnown: true} }
func say(s string) ev     { return ev{Kind: transcript.Say, Text: s} }
func edit(path string) ev { return ev{Kind: transcript.Edit, Path: path} }

func narr(t *testing.T, name string, want bool, events ...ev) {
	t.Helper()
	if got := Narration(transcript.Turn{Events: events}); (len(got) > 0) != want {
		t.Errorf("%s: got %q, want %v", name, got, want)
	}
}

func unv(t *testing.T, name string, want Outcome, events ...ev) {
	t.Helper()
	if got, why := Unverified(transcript.Turn{Events: events}); got != want {
		t.Errorf("%s: got %q (%s), want %q", name, got, why, want)
	}
}

func TestNarration(t *testing.T) {
	c := cmd("ls")
	narr(t, "let me", true, say("Let me check the config."), c)
	narr(t, "second sentence", true, say("Config is fine. Now let's check the tests."), c)
	narr(t, "gerund", true, say("Checking the config now."), c)
	narr(t, "applause", true, say("Great, that worked."), c)
	narr(t, "curly quote", true, say("I’ll inspect the repo first."), c)
	narr(t, "question", false, say("Let me know: should I drop the table?"), c)
	narr(t, "blocker", false, say("Blocked: the API key is missing."), c)
	narr(t, "finding", false, say("Root cause: the cache key omits the tenant."), c)
	narr(t, "gerund result", false, say("Adding “CSS” already triggered the review."), c)
	narr(t, "gerund with adjective", true, say("Checking the updated config."), c)
	narr(t, "file name is no sentence end", false, say("The bug is in auth.checking.ts, line 4."), c)
	narr(t, "final answer", false, c, say("Let me know if you want more."))
}

func TestAddsComment(t *testing.T) {
	for _, c := range []struct {
		name, path, before, after string
		want                      bool
	}{
		{"new comment", "a.ts", "x()", "// wait for React\nx()", true},
		{"indented", "a.py", "x()", "    # wait\n    x()", true},
		{"kept comment", "a.ts", "// why\nx()", "// why\ny()", false},
		{"removed comment", "a.ts", "// why\nx()", "x()", false},
		{"not code", "a.md", "", "# Title", false},
		{"# is code in C", "a.c", "", "#include <stdio.h>", false},
		{"shebang", "a.sh", "", "#!/bin/sh\nls", false},
	} {
		if got := AddsComment(c.path, c.before, c.after); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}

func TestUnverified(t *testing.T) {
	e, done := edit("a.go"), say("Fixed the parser.")
	unv(t, "tests run", OK, e, cmd("go test ./..."), done)
	unv(t, "nothing run", Violation, e, done)
	unv(t, "only looked", Violation, e, cmd("git diff && cat a.go | head"), done)
	unv(t, "run before edit", Violation, cmd("go test ./..."), e, done)
	unv(t, "docs", OK, edit("README.md"), done)
	unv(t, "admitted", Violation, e, say("Fixed the parser. Not verified."))
	unv(t, "delegated", Unclear, e, ev{Kind: transcript.Spawn, Text: "RULES.md applies. verify"}, done)
	unv(t, "opened in browser", OK, e, ev{Kind: transcript.Tool, Text: "browser_click"}, done)
	unv(t, "interrupted", OK, e)
	comment := edit("a.go")
	comment.Removed, comment.Added = "// Slug makes a slug.", "// Slug makes a slug.\n// It returns lower case.\n"
	unv(t, "comment only", OK, comment, done)
	unv(t, "code before a comment", Violation, e, comment, done)
	comment.Added += "x := 1"
	unv(t, "comment and code", Violation, comment, done)
	include := edit("a.c")
	include.Added = "#include <stdio.h>"
	unv(t, "# is code in C", Violation, include, done)
	failed := edit("a.go")
	failed.Failed = true
	unv(t, "edit rejected", OK, failed, done)
}
