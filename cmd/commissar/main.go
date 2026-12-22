// Command commissar gives Claude Code and Codex a constitution and holds them to it.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/sizzlorox/commissar/internal/constitution"
	"github.com/sizzlorox/commissar/internal/hook"
	"github.com/sizzlorox/commissar/internal/setup"
)

const usage = `usage:
  commissar install [-load-principle NAME] [FILE]
                                add the hooks, with FILE or the built-in constitution
  commissar uninstall           take commissar out again
  commissar pause | resume      stop checking, start again
  commissar sync [-check]       copy the constitution into ~/.codex/AGENTS.md
  commissar compare FILE        list principles whose wording FILE lacks
  commissar approve             accept the load check for a reworded principle
  commissar stats               count what the rules and checks found
  commissar version             print the version

hooks (JSON on stdin):
  commissar hook claude|codex     PreToolUse: enforce the hard rules
  commissar start claude|codex    SessionStart, SubagentStart: load the constitution
  commissar review claude|codex   Stop: review the turn, send the agent back once`

func main() {
	log.SetFlags(0)
	home, err := os.UserHomeDir()
	if err != nil {
		log.Fatal(err)
	}
	args := os.Args[1:]
	if len(args) == 0 {
		log.Fatal(usage)
	}
	switch args[0] {
	case "hook", "start", "review":
		if len(args) != 2 || args[1] != "claude" && args[1] != "codex" {
			log.Fatal(usage)
		}
		c := hook.Config{CLI: args[1], Home: home, GOOS: runtime.GOOS}
		var out []byte
		switch args[0] {
		case "hook":
			out = hook.Run(c, os.Stdin)
		case "start":
			out, err = hook.Start(c, os.Stdin)
		case "review":
			out, err = hook.Review(c, os.Stdin)
		}
		if err != nil {
			log.Fatal("commissar: ", err)
		}
		os.Stdout.Write(out)
	case "version":
		// Go fills this in from the git tag or commit.
		if info, ok := debug.ReadBuildInfo(); ok {
			fmt.Println(info.Main.Version)
		}
	case "stats":
		counts, err := hook.Stats(home)
		if err != nil {
			log.Fatal(err)
		}
		for _, k := range slices.Sorted(maps.Keys(counts)) {
			fmt.Printf("%6d  %s\n", counts[k], k)
		}
	case "install":
		install(home, args[1:])
	case "uninstall":
		if err := setup.Uninstall(home, os.Stdout); err != nil {
			log.Fatal(err)
		}
	case "pause", "resume":
		mode := map[string]string{"pause": "off", "resume": "on"}[args[0]]
		if err := constitution.WriteFile(filepath.Join(home, ".commissar", "mode"), mode+"\n"); err != nil {
			log.Fatal(err)
		}
		fmt.Println(map[string]string{"off": "Paused in every session, including the file protection. Run commissar resume to turn it back on.", "on": "Checking again."}[mode])
	case "sync":
		fs := flag.NewFlagSet("sync", flag.ExitOnError)
		check := fs.Bool("check", false, "report drift without writing")
		_ = fs.Parse(args[1:])
		drift, err := config(home).Sync(!*check)
		if err != nil {
			log.Fatal(err)
		}
		switch {
		case !drift:
			fmt.Println("Codex copy is up to date.")
		case *check:
			fmt.Println("Codex copy is out of date. Run: commissar sync")
			os.Exit(1)
		default:
			fmt.Println("Codex copy updated. The old file is in ~/.commissar/backup.")
		}
	case "compare":
		if len(args) != 2 {
			log.Fatal(usage)
		}
		missing, err := config(home).Compare(args[1])
		if err != nil {
			log.Fatal(err)
		}
		for _, m := range missing {
			fmt.Println(m)
		}
		if len(missing) > 0 {
			os.Exit(1)
		}
	case "approve":
		approve(config(home))
	default:
		log.Fatal(usage)
	}
}

func install(home string, args []string) {
	fs := flag.NewFlagSet("install", flag.ExitOnError)
	name := fs.String("load-principle", "", "name of the principle behind the load check")
	_ = fs.Parse(args)
	if fs.NArg() > 1 {
		log.Fatal(usage)
	}
	_, err := os.Stat(filepath.Join(home, ".commissar", "config.json"))
	if fs.NArg() == 1 || err != nil {
		if fs.NArg() == 0 && *name == "" {
			*name = constitution.DefaultLoadPrinciple
		}
		if err := constitution.Init(home, fs.Arg(0), *name); err != nil {
			log.Fatal(err)
		}
	}
	self, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	if err := setup.Install(home, self, os.Stdout); err != nil {
		log.Fatal(err)
	}
	fmt.Println("Commissar is installed. New sessions use it; pause it with: commissar pause")
}

func config(home string) constitution.Config {
	c, err := constitution.Load(home)
	if err != nil {
		log.Fatal(err)
	}
	return c
}

// approve is for the user: the hook stops agents from running it.
func approve(c constitution.Config) {
	if c.LoadPrinciple == "" {
		log.Fatal("No load principle is set, so there is nothing to approve.")
	}
	text, err := c.LoadText()
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("Current wording:\n%s\n\nThe check blocks load tools, busy loops and 4 or more identical parallel copies of a command.\nDoes that still fit? Type yes: ", text)
	answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	if strings.TrimSpace(answer) != "yes" {
		log.Fatal("Not approved; the check stays off while the wording differs.")
	}
	if err := c.Approve(); err != nil {
		log.Fatal(err)
	}
	fmt.Println("Approved.")
}
