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
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ChristophBe/dev-flow/internal/app"
	"github.com/ChristophBe/dev-flow/internal/engine"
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
  pending [--json]             list steps waiting for an answer
  answer <run-id> <step> [text...] [--reject]
                               answer a waiting input/approve step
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
	ctx, stop := interruptContext(stderr)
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
	case "pending":
		return cmdPending(a, rest, stdout, stderr)
	case "answer":
		return cmdAnswer(a, rest, stdout, stderr)
	case "mcp":
		return report(stderr, mcp.Serve(ctx, a))
	case "-h", "--help", "help":
		fmt.Fprint(stdout, usage)
		return 0
	}
	fmt.Fprintf(stderr, "unknown command %q\n\n%s", cmd, usage)
	return 2
}

// interruptContext is cancelled by the first interrupt (ctrl+c). Deferred
// cleanup blocks ignore that, but a second interrupt aborts them (engine.WithAbort).
func interruptContext(stderr io.Writer) (context.Context, func()) {
	sigs := make(chan os.Signal, 2)
	signal.Notify(sigs, os.Interrupt)
	ctx, abort, stop := watchInterrupts(sigs, stderr)
	return engine.WithAbort(ctx, abort), func() {
		signal.Stop(sigs)
		stop()
	}
}

// watchInterrupts turns a stream of interrupts into two contexts: the first
// interrupt cancels ctx, the second also ends abort (deferred cleanup is cut
// short, see engine.WithAbort); later ones are ignored. stop releases the
// goroutine and both contexts.
func watchInterrupts(sigs <-chan os.Signal, stderr io.Writer) (ctx, abort context.Context, stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	abort, abortCancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		for n := 0; ; n++ {
			select {
			case <-sigs:
			case <-done:
				return
			}
			switch n {
			case 0:
				// neutral wording: this also fires for commands without any defers
				fmt.Fprintln(stderr, "interrupted; press ctrl+c again to abort deferred cleanup")
				cancel()
			case 1:
				fmt.Fprintln(stderr, "aborting deferred cleanup")
				abortCancel()
			}
		}
	}()
	return ctx, abort, func() {
		close(done)
		cancel()
		abortCancel()
	}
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

// parseInterspersed parses flags that may appear before, between or after the
// positional arguments, which it returns.
func parseInterspersed(fs *flag.FlagSet, args []string, stderr io.Writer) (pos []string, code int, done bool) {
	for len(args) > 0 {
		if code, done := parseFlags(fs, args, stderr); done {
			return nil, code, true
		}
		args = fs.Args()
		if len(args) > 0 {
			pos, args = append(pos, args[0]), args[1:]
		}
	}
	return pos, 0, false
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
	pos, code, done := parseInterspersed(fs, args, stderr)
	if done {
		return code
	}
	if len(pos) != 1 {
		fmt.Fprintln(stderr, "usage: dev-flow run <workflow> [-p k=v]... [--json]")
		return 2
	}
	name := pos[0]

	announce := announceWaiting(stderr)
	onUpdate := announce
	if !*asJSON {
		progress := progressPrinter(stderr)
		onUpdate = func(r store.Run) { progress(r); announce(r) }
	}
	r, err := a.Run(ctx, name, params, onUpdate)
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

// progressPrinter reports step starts, live output and step ends on w. It
// works on the run snapshots, so it needs no other hook in the engine.
func progressPrinter(w io.Writer) func(store.Run) {
	type seen struct {
		id      string
		started bool
		printed int // bytes of output already shown
		done    bool
	}
	state := map[int]*seen{}
	return func(r store.Run) {
		for i, row := range r.Rows() {
			s, st := row.Step, state[i]
			if st == nil || st.id != s.ID {
				st = &seen{id: s.ID}
				state[i] = st
			}
			if s.Status == store.Pending || s.Status == store.Waiting {
				continue
			}
			if !st.started {
				st.started = true
				fmt.Fprintf(w, "▶ %s\n", s.ID)
			}
			if out := s.Output; len(out) > st.printed {
				for _, l := range strings.SplitAfter(out[st.printed:], "\n") {
					if l != "" {
						fmt.Fprintf(w, "  %s │ %s", s.ID, strings.TrimSuffix(l, "\n")+"\n")
					}
				}
				st.printed = len(out)
			}
			if !st.done && s.Status != store.Running {
				st.done = true
				icon := map[string]string{store.Success: "✓", store.Failed: "✗", store.Skipped: "–"}[s.Status]
				dur := ""
				if !s.Started.IsZero() {
					dur = fmt.Sprintf(" (%s)", time.Since(s.Started).Round(100*time.Millisecond))
				}
				fmt.Fprintf(w, "%s %s%s\n", icon, s.ID, dur)
			}
		}
	}
}

// announceWaiting tells the user on stderr when a step starts waiting for an answer.
func announceWaiting(stderr io.Writer) func(store.Run) {
	waiting := false
	return func(r store.Run) {
		w, ok := r.Waiting()
		if ok && !waiting {
			hint := fmt.Sprintf("dev-flow answer %s %s <text>", r.ID, w.ID)
			if w.Kind == "approve" {
				hint = fmt.Sprintf("dev-flow answer %s %s [comment]   (add --reject to reject)", r.ID, w.ID)
			}
			fmt.Fprintf(stderr, "waiting for %s in step %q:\n%s\nanswer with: %s\n", w.Kind, w.ID, w.Question, hint)
		}
		waiting = ok
	}
}

func cmdPending(a app.App, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("pending", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print JSON")
	if code, done := parseFlags(fs, args, stderr); done {
		return code
	}
	ps, err := a.Pending()
	if err != nil {
		return report(stderr, err)
	}
	if *asJSON {
		if ps == nil {
			ps = []app.Pending{}
		}
		return report(stderr, printJSON(stdout, ps))
	}
	for _, p := range ps {
		fmt.Fprintf(stdout, "%s\t%s\t%s\t%s\t%s\n", p.RunID, p.Step, p.Kind, p.Workflow, strings.ReplaceAll(strings.TrimSpace(p.Question), "\n", " ⏎ "))
	}
	return 0
}

func cmdAnswer(a app.App, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("answer", flag.ContinueOnError)
	reject := fs.Bool("reject", false, "reject an approve step (the text is the comment)")
	pos, code, done := parseInterspersed(fs, args, stderr)
	if done {
		return code
	}
	if len(pos) < 2 {
		fmt.Fprintln(stderr, "usage: dev-flow answer <run-id> <step> [text...] [--reject]")
		return 2
	}
	ans := store.Answer{Text: strings.Join(pos[2:], " "), Approved: !*reject}
	if err := a.Answer(pos[0], pos[1], ans); err != nil {
		return report(stderr, err)
	}
	fmt.Fprintf(stdout, "answered %s in run %s\n", pos[1], pos[0])
	return 0
}
