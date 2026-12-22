// Command dev-flow runs project workflows from a TUI, the CLI or an MCP server.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ChristophBe/dev-flow/internal/app"
	"github.com/ChristophBe/dev-flow/internal/mcp"
	"github.com/ChristophBe/dev-flow/internal/store"
	"github.com/ChristophBe/dev-flow/internal/ui"
)

const usage = `usage: dev-flow [command]

commands:
  (none)                       open the TUI
  list [--json]                list workflows
  run <workflow> [-p k=v]...   run a workflow [--json]
  runs [--json]                list stored runs
  result <run-id> [step]       print a step's stored output (default: last step)
  mcp                          serve MCP over stdio
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run returns the process exit code: 0 ok, 1 runtime error, 2 usage error.
func run(args []string, stdout, stderr io.Writer) int {
	dir, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	a := app.App{Dir: dir}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	cmd, rest := "", []string(nil)
	if len(args) > 0 {
		cmd, rest = args[0], args[1:]
	}
	switch cmd {
	case "":
		return report(stderr, runTUI(a, stdout))
	case "list":
		return cmdList(a, rest, stdout, stderr)
	case "run":
		return cmdRun(ctx, a, rest, stdout, stderr)
	case "runs":
		return cmdRuns(a, rest, stdout, stderr)
	case "result":
		return cmdResult(a, rest, stdout, stderr)
	case "mcp":
		return report(stderr, mcp.Serve(ctx, a))
	case "-h", "--help", "help":
		fmt.Fprint(stdout, usage)
		return 0
	}
	fmt.Fprintf(stderr, "unknown command %q\n\n%s", cmd, usage)
	return 2
}

func report(stderr io.Writer, err error) int {
	if err == nil {
		return 0
	}
	fmt.Fprintln(stderr, "error:", err)
	return 1
}

func runTUI(a app.App, stdout io.Writer) error {
	m, err := ui.New(a)
	if err != nil {
		return err
	}
	_, err = tea.NewProgram(m, tea.WithOutput(stdout), tea.WithAltScreen()).Run()
	return err
}

// parseFlags parses args into fs, returning (exitCode, done).
func parseFlags(fs *flag.FlagSet, args []string, stderr io.Writer) (int, bool) {
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, true
		}
		return 2, true
	}
	return 0, false
}

func printJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func cmdList(a app.App, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print JSON")
	if code, done := parseFlags(fs, args, stderr); done {
		return code
	}
	ws, err := a.Workflows()
	if err != nil {
		return report(stderr, err)
	}
	if *asJSON {
		return report(stderr, printJSON(stdout, ws))
	}
	for _, w := range ws {
		fmt.Fprintf(stdout, "%s\t%s\n", w.Name, w.Description)
	}
	return 0
}

// paramFlags collects repeated -p key=value flags.
type paramFlags map[string]string

func (p paramFlags) String() string { return "" }
func (p paramFlags) Set(s string) error {
	k, v, ok := strings.Cut(s, "=")
	if !ok || k == "" {
		return fmt.Errorf("param %q must be key=value", s)
	}
	p[k] = v
	return nil
}

func cmdRun(ctx context.Context, a app.App, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print JSON")
	params := paramFlags{}
	fs.Var(params, "p", "param key=value (repeatable)")
	// the workflow name may appear before, between or after the flags
	var pos []string
	for len(args) > 0 {
		if code, done := parseFlags(fs, args, stderr); done {
			return code
		}
		args = fs.Args()
		if len(args) > 0 {
			pos, args = append(pos, args[0]), args[1:]
		}
	}
	if len(pos) != 1 {
		fmt.Fprintln(stderr, "usage: dev-flow run <workflow> [-p k=v]... [--json]")
		return 2
	}
	name := pos[0]

	r, err := a.Run(ctx, name, params, nil)
	if r.ID == "" { // never started: unknown workflow, bad params, load error
		fmt.Fprintln(stderr, "error:", err)
		return 2
	}
	if *asJSON {
		_ = printJSON(stdout, r)
	} else {
		printRun(stdout, r)
	}
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	return 0
}

func printRun(w io.Writer, r store.Run) {
	fmt.Fprintf(w, "run %s: %s\n", r.ID, r.Status)
	for _, row := range r.Rows() {
		note := ""
		if row.Step.Max > 0 {
			note = fmt.Sprintf(" (%d/%d iterations)", len(row.Step.Iterations), row.Step.Max)
		}
		fmt.Fprintf(w, "  %s%-8s %s%s\n", strings.Repeat("  ", row.Depth), row.Step.Status, row.Step.ID, note)
	}
}

func cmdRuns(a app.App, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("runs", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print JSON")
	if code, done := parseFlags(fs, args, stderr); done {
		return code
	}
	runs, err := a.Runs()
	if err != nil {
		return report(stderr, err)
	}
	if *asJSON {
		return report(stderr, printJSON(stdout, runs))
	}
	for _, r := range runs {
		fmt.Fprintf(stdout, "%s\t%s\t%s\n", r.ID, r.Workflow, r.Status)
	}
	return 0
}

func cmdResult(a app.App, args []string, stdout, stderr io.Writer) int {
	if len(args) < 1 || len(args) > 2 {
		fmt.Fprintln(stderr, "usage: dev-flow result <run-id> [step]")
		return 2
	}
	step := ""
	if len(args) == 2 {
		step = args[1]
	}
	out, err := a.Result(args[0], step)
	if err != nil {
		return report(stderr, err)
	}
	fmt.Fprint(stdout, out)
	return 0
}
