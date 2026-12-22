package setup

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sizzlorox/commissar/internal/constitution"
)

func put(t *testing.T, p, s string) {
	t.Helper()
	if err := constitution.WriteFile(p, s); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const mine = `{
  "zeta": 1.50,
  "hooks": {
    "Stop": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "my-tool review claude && echo a > b"
          }
        ]
      }
    ],
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {
            "type": "command",
            "command": "rtk hook claude"
          }
        ]
      }
    ]
  },
  "alpha": "caf\u00e9"
}
`

func TestInstallThenUninstallLeavesNoTrace(t *testing.T) {
	for name, text := range map[string]string{
		"unix": mine, "windows": strings.ReplaceAll(mine, "\n", "\r\n"), "tabs": strings.ReplaceAll(mine, "  ", "\t"), "no hooks": "{\n  \"a\": 1\n}\n",
	} {
		h := t.TempDir()
		self := filepath.Join(h, "download", "commissar")
		put(t, self, "program")
		claude, codex := settings(h)["claude"], settings(h)["codex"]
		put(t, claude, text)
		put(t, codex, text)
		if err := constitution.Init(h, "", constitution.DefaultLoadPrinciple); err != nil {
			t.Fatal(err)
		}
		for range 2 { // the second install must not add anything twice
			if err := Install(h, self, io.Discard); err != nil {
				t.Fatal(err)
			}
		}
		got := read(t, claude)
		if n := strings.Count(got, "bin/commissar"); n != 4 {
			t.Errorf("%s: %d hooks, want 4\n%s", name, n, got)
		}
		if read(t, binary(h)) != "program" {
			t.Error("the program wasn't copied")
		}
		if err := Uninstall(h, io.Discard); err != nil {
			t.Fatal(err)
		}
		if got := read(t, claude); got != text {
			t.Errorf("%s: claude settings differ\n%s", name, got)
		}
		if got := read(t, codex); got != text {
			t.Errorf("%s: codex hooks differ\n%s", name, got)
		}
		left, _ := os.ReadDir(filepath.Join(h, ".commissar"))
		if len(left) != 1 || left[0].Name() != "backup" {
			t.Errorf("%s: left behind %v", name, left)
		}
	}
}

func TestUninstallKeepsWhatIsYours(t *testing.T) {
	h := t.TempDir()
	put(t, filepath.Join(h, "rules.md"), "# Mine\n")
	agents := filepath.Join(h, ".codex", "AGENTS.md")
	put(t, agents, "Personal.\n")
	if err := constitution.Init(h, filepath.Join(h, "rules.md"), ""); err != nil {
		t.Fatal(err)
	}
	c, err := constitution.Load(h)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Sync(true); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(h, ".commissar", "constitution.md")
	put(t, own, "# Edited by hand\n")
	if err := Uninstall(h, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := read(t, agents); got != "# Mine\n\nPersonal.\n" {
		t.Errorf("AGENTS.md: %q", got)
	}
	if read(t, own) != "# Edited by hand\n" || read(t, filepath.Join(h, "rules.md")) != "# Mine\n" {
		t.Error("the user's files changed")
	}
}

func TestBrokenSettingsAreLeftAlone(t *testing.T) {
	h := t.TempDir()
	self := filepath.Join(h, "commissar")
	put(t, self, "program")
	bad := "{ // comment\n}"
	put(t, settings(h)["claude"], bad)
	if err := Install(h, self, io.Discard); err == nil || read(t, settings(h)["claude"]) != bad {
		t.Errorf("must refuse and not write: %v", err)
	}
}
