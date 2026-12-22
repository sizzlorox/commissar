package constitution

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const rules = "# The Constitution\n\n- **One.** First.\n- **Two.** Second.\n\n## More\n\n- Third.\n"

func setup(t *testing.T, copyText string) (Config, string) {
	t.Helper()
	h := t.TempDir()
	for p, s := range map[string]string{filepath.Join(h, "rules.md"): rules, codexPath(h): copyText} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := Init(h, filepath.Join(h, "rules.md"), "One"); err != nil {
		t.Fatal(err)
	}
	c, err := Load(h)
	if err != nil {
		t.Fatal(err)
	}
	return c, codexPath(h)
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSync(t *testing.T) {
	personal := "\r\n## Personal workflow\r\nKeep me.\r\n"
	old := strings.ReplaceAll("# The Constitution\n\n- **One.** First.\n\n## More\n\n- Third.\n", "\n", "\r\n")
	h, p := setup(t, old+personal)
	if drift, err := h.Sync(false); err != nil || !drift {
		t.Fatalf("check: drift=%v err=%v", drift, err)
	}
	if read(t, p) != old+personal {
		t.Fatal("a check must not write")
	}
	if _, err := h.Sync(true); err != nil {
		t.Fatal(err)
	}
	got := read(t, p)
	want := strings.ReplaceAll(begin+"\n"+rules+end+"\n", "\n", "\r\n") + personal
	if got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	if drift, _ := h.Sync(true); drift || read(t, p) != got {
		t.Error("second sync should change nothing")
	}
	if b := read(t, filepath.Join(h.home, ".commissar", "backup", "AGENTS.md")); b != old+personal {
		t.Error("the replaced file should be backed up")
	}
}

func TestSyncKeepsUnknownText(t *testing.T) {
	h, p := setup(t, "# The Constitution\n\n- **One.** First.\n- My own note.\n- Third.\n")
	before := read(t, p)
	if _, err := h.Sync(true); err == nil || read(t, p) != before {
		t.Errorf("must refuse to overwrite text that isn't in the constitution, err=%v", err)
	}
}

func TestSyncNoCopyYet(t *testing.T) {
	h, p := setup(t, "Mine.\n")
	if _, err := h.Sync(true); err != nil {
		t.Fatal(err)
	}
	if got := read(t, p); got != begin+"\n"+rules+end+"\n\nMine.\n" {
		t.Errorf("%q", got)
	}
}

func TestCompare(t *testing.T) {
	h, _ := setup(t, "")
	f := filepath.Join(h.home, "PRINCIPLES.md")
	if err := os.WriteFile(f, []byte("- One. First.\n- Third.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	missing, err := h.Compare(f)
	if err != nil || len(missing) != 1 || !strings.Contains(missing[0], "Two") {
		t.Errorf("%v %v", missing, err)
	}
}

func TestInit(t *testing.T) {
	h, _ := setup(t, "")
	if h.Reworded() {
		t.Error("init should approve the current wording")
	}
	if err := Init(h.home, h.Constitution, ""); err == nil {
		t.Error("a second init must not replace the config")
	}
	if err := Init(t.TempDir(), h.Constitution, "Missing"); err == nil {
		t.Error("an unknown principle should be refused")
	}
	if c, err := Load(t.TempDir()); err != nil || c.Reworded() {
		t.Errorf("no config: %v", err)
	}
}

func TestDefault(t *testing.T) {
	h := t.TempDir()
	if err := Init(h, "", DefaultLoadPrinciple); err != nil {
		t.Fatal(err)
	}
	c, err := Load(h)
	if err != nil || c.Reworded() || read(t, c.Constitution) != Default {
		t.Errorf("default not installed and approved: %+v %v", c, err)
	}
	if text, err := (Config{home: h}).Session("claude", ""); err != nil || !strings.Contains(text, "# The Constitution") {
		t.Errorf("without a config the default should load: %v", err)
	}
}

func TestSessionLoadsOnce(t *testing.T) {
	c, _ := setup(t, "")
	needs := func(cli, agent string) bool {
		t.Helper()
		text, err := c.Session(cli, agent)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(text, "**Two.** Second.")
	}
	if !needs("claude", "") || !needs("codex", "") {
		t.Error("nothing loads it yet, so commissar should")
	}
	if err := WriteFile(filepath.Join(c.home, ".claude", "CLAUDE.md"), "# Mine\r\n@~/rules.md\r\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Sync(true); err != nil {
		t.Fatal(err)
	}
	if needs("claude", "") || needs("claude", "general-purpose") || needs("codex", "") {
		t.Error("already loaded, so it should not load twice")
	}
	if !needs("claude", "Explore") {
		t.Error("Explore skips CLAUDE.md and needs it")
	}
}
