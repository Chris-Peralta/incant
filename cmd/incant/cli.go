package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Chris-Peralta/incant/base"
	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/daemon"
	"github.com/Chris-Peralta/incant/internal/protocol"
)

// daemonStatus asks a running daemon its status, starting none.
func daemonStatus() (protocol.Status, error) {
	ep, err := daemon.Find()
	if err != nil {
		return protocol.Status{}, err
	}
	c, err := ep.Dial()
	if err != nil {
		return protocol.Status{}, errors.New("no daemon runs")
	}
	defer c.Close()
	return askStatus(c, bufio.NewReader(c))
}

func runStatus(args []string) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print the status as JSON")
	parseFlags(fs, args)
	st, err := daemonStatus()
	if err != nil {
		fmt.Fprintf(os.Stderr, "incant status: %v\n", err)
		return 1
	}
	if *asJSON {
		data, _ := json.MarshalIndent(st, "", "  ")
		fmt.Println(string(data))
		return 0
	}
	mic := "closed"
	if st.MicrophoneOpen {
		mic = "open"
	}
	if st.Muted {
		mic = "muted"
	}
	fmt.Printf("incant %s (build %s, protocol %d), pid %d, up %.0f s\n", st.EngineVersion, st.Build, st.ProtocolVersion, st.PID, st.Uptime)
	fmt.Printf("flags: %s\n", strings.Join(st.Args, " "))
	listening := "awake"
	if st.Asleep {
		listening = "asleep"
	}
	fmt.Printf("%s, microphone %s\n", listening, mic)
	fmt.Println("clients:")
	if len(st.Clients) == 0 {
		fmt.Println("  none")
	}
	for _, c := range st.Clients {
		note := ""
		if !c.Approved {
			note = ", waiting for approval (incant allow)"
		}
		if c.Hung {
			note += ", not answering"
		}
		fmt.Printf("  %s, %s, run by %s%s\n", c.Name, c.Role, c.Identity, note)
	}
	fmt.Println("grammars:")
	if len(st.Grammars) == 0 {
		fmt.Println("  none")
	}
	for _, g := range st.Grammars {
		note := ""
		if g.Global {
			note += ", global"
		}
		if g.Heard {
			note += ", heard"
		}
		fmt.Printf("  %s's %s%s\n", g.Client, g.Name, note)
	}
	return 0
}

func runClients(args []string) int {
	fs := flag.NewFlagSet("clients", flag.ContinueOnError)
	parseFlags(fs, args)
	c, err := loadConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "incant clients: %v\n", err)
		return 1
	}
	fmt.Println("approved, each by the executable the OS names for it:")
	if len(c.Approved) == 0 {
		fmt.Println("  none")
	}
	for _, a := range c.Approved {
		fmt.Printf("  %s\n", a)
	}
	fmt.Println("waiting:")
	waiting := waitingClients()
	if len(waiting) == 0 {
		fmt.Println("  none")
	}
	for _, w := range waiting {
		fmt.Printf("  %s, run by %s\n", w.Name, w.Identity)
	}
	return 0
}

// waitingClients are the clients connected that the user has not
// approved.
func waitingClients() []protocol.ClientStatus {
	st, err := daemonStatus()
	if err != nil {
		return nil
	}
	var out []protocol.ClientStatus
	for _, c := range st.Clients {
		if !c.Approved && filepath.IsAbs(c.Identity) {
			out = append(out, c)
		}
	}
	return out
}

// runAllow approves an executable, or the one client waiting.
func runAllow(args []string) int {
	fs := flag.NewFlagSet("allow", flag.ContinueOnError)
	parseFlags(fs, args)
	var exe string
	switch fs.NArg() {
	case 0:
		waiting := waitingClients()
		ids := map[string]bool{}
		for _, w := range waiting {
			ids[w.Identity] = true
		}
		if len(ids) != 1 {
			fmt.Fprintln(os.Stderr, "incant allow: name the executable to approve; waiting:")
			for _, w := range waiting {
				fmt.Fprintf(os.Stderr, "  %s, run by %s\n", w.Name, w.Identity)
			}
			return 2
		}
		exe = waiting[0].Identity
	case 1:
		var err error
		if exe, err = resolveExe(fs.Arg(0)); err != nil {
			fmt.Fprintf(os.Stderr, "incant allow: %v\n", err)
			return 1
		}
	default:
		fmt.Fprintln(os.Stderr, "usage: incant allow [executable]")
		return 2
	}
	if err := allow(exe); err != nil {
		fmt.Fprintf(os.Stderr, "incant allow: %v\n", err)
		return 1
	}
	fmt.Printf("approved %s\n", exe)
	return 0
}

func allow(exe string) error {
	if isIncant(exe) {
		return fmt.Errorf("%s is Incant, which acts for the program that runs it: approve that program", exe)
	}
	return updateConfig(func(c *config) {
		if !slices.Contains(c.Approved, exe) {
			c.Approved = append(c.Approved, exe)
		}
	})
}

func runRevoke(args []string) int {
	fs := flag.NewFlagSet("revoke", flag.ContinueOnError)
	parseFlags(fs, args)
	if fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: incant revoke <executable>")
		return 2
	}
	exe := fs.Arg(0)
	if r, err := resolveExe(exe); err == nil {
		exe = r
	}
	found := false
	err := updateConfig(func(c *config) {
		n := len(c.Approved)
		c.Approved = slices.DeleteFunc(c.Approved, func(a string) bool { return a == exe })
		found = len(c.Approved) < n
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "incant revoke: %v\n", err)
		return 1
	}
	if !found {
		fmt.Fprintf(os.Stderr, "incant revoke: %s was not approved\n", exe)
		return 1
	}
	fmt.Printf("revoked %s\n", exe)
	return 0
}

// resolveExe is the path the OS names an executable by: absolute, with
// links followed.
func resolveExe(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	if info.IsDir() || info.Mode()&0o111 == 0 {
		return "", fmt.Errorf("%s is not an executable", real)
	}
	return real, nil
}

// runBase shows the base vocabulary with the user's change, or changes
// it: the wake phrase, a word renamed, whether one-word commands chain
// without the separator, or back to the shipped base.
func runBase(args []string) int {
	fs := flag.NewFlagSet("base", flag.ContinueOnError)
	shipped := fs.Bool("shipped", false, "print the shipped base vocabulary, as JSON, and nothing else")
	parseFlags(fs, args)
	rest := fs.Args()
	if *shipped {
		os.Stdout.Write(base.Shipped())
		return 0
	}
	var change func(*config)
	switch {
	case len(rest) == 0:
	case rest[0] == "wake" && len(rest) > 1:
		wake := strings.Join(rest[1:], " ")
		change = func(c *config) { c.Base.Wake = wake }
	case rest[0] == "rename" && len(rest) == 3:
		from, to := grammar.Normalize(rest[1]), grammar.Normalize(rest[2])
		if !baseWord(from) {
			fmt.Fprintf(os.Stderr, "incant base: %q is no word of the base\n", from)
			return 1
		}
		change = func(c *config) {
			if c.Base.Rename == nil {
				c.Base.Rename = map[string]string{}
			}
			if from == to {
				delete(c.Base.Rename, from)
			} else {
				c.Base.Rename[from] = to
			}
		}
	case rest[0] == "separator" && len(rest) == 2 && (rest[1] == "optional" || rest[1] == "required"):
		optional := rest[1] == "optional"
		change = func(c *config) { c.Base.OptionalSeparator = &optional }
	case rest[0] == "reset" && len(rest) == 1:
		change = func(c *config) { c.Base = grammar.BaseChange{} }
	default:
		fmt.Fprintln(os.Stderr, "usage: incant base [wake <words> | rename <word> <to> | separator optional|required | reset]\n"+
			"rename a word of several by quoting it: incant base rename 'sleep now' 'nap time'\n"+
			"separator optional lets a one-word command chain without the separator, at a cost:\n"+
			"about 1 in 300 commands said with it is misheard, and up to 1 in 50 of some kinds")
		return 2
	}
	if change != nil {
		if err := updateConfig(change); err != nil {
			fmt.Fprintf(os.Stderr, "incant base: %v\n", err)
			return 1
		}
	}
	c, err := loadConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "incant base: %v\n", err)
		return 1
	}
	b := base.Default().Changed(c.Base)
	fmt.Printf("wake: %s\nsleep: %s\ndrop: %s\nseparator: %s\nender: %s\n", b.Wake, b.Sleep, b.Drop, b.Separator, b.Ender)
	if b.OptionalSeparator {
		fmt.Println("separator optional: one-word commands chain without it")
	}
	for _, from := range sortedKeys(c.Base.Rename) {
		fmt.Printf("renamed: %s to %s\n", from, c.Base.Rename[from])
	}
	if change != nil {
		fmt.Println("A running daemon hears this within 2 s, and tells its clients.")
		if rest[0] == "separator" {
			fmt.Println("A client that sets the separator itself overrides this.")
		}
	}
	return 0
}

// baseWord says w is a word of the shipped base a user may rename.
func baseWord(w string) bool {
	b := base.Default()
	if slices.Contains([]string{b.Sleep, b.Drop, b.Separator, b.Ender}, w) {
		return true
	}
	for _, entries := range b.Lists {
		if slices.ContainsFunc(entries, func(e grammar.Entry) bool { return e.Words == w }) {
			return true
		}
	}
	return false
}

func sortedKeys(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
