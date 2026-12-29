// Command blueprint runs project workflows from a TUI, the CLI or an MCP server.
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
	"sync"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/term"

	"github.com/ChristophBe/blueprint/internal/app"
	"github.com/ChristophBe/blueprint/internal/engine"
	"github.com/ChristophBe/blueprint/internal/mcp"
	"github.com/ChristophBe/blueprint/internal/store"
	"github.com/ChristophBe/blueprint/internal/ui"
)

const usage = `usage: blueprint [command]

commands:
  (none)                       open the TUI
  list [--json]                list workflows
  run <workflow> [-p k=v]...   run a workflow [--json] [--quiet]
                               step progress goes to stderr (not stdout), also
                               when piped; --json and --quiet turn it off
  resume <run-id> [--fix] [--json] [--quiet]
                               continue a stopped, failed or dead run from its
                               saved steps (ctrl+c stops a run, it can be resumed);
                               --fix continues with the workflow as edited since
                               (finished steps must stay unchanged)
  runs [--json]                list stored runs
  result <run-id> [step] [--json]  print a step's stored output (default: last step);
                               --json prints its parsed data (output_format: json);
                               exits 1 with a message if the step has no data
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
		sayln(stderr, "error:", err)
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
	case "resume":
		return cmdResume(ctx, a, rest, stdout, stderr)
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
		say(stdout, usage)
		return 0
	}
	sayf(stderr, "unknown command %q\n\n%s", cmd, usage)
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
				sayln(stderr, "interrupted; press ctrl+c again to abort deferred cleanup")
				cancel()
			case 1:
				sayln(stderr, "aborting deferred cleanup")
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
	sayln(stderr, "error:", err)
	return 1
}

func runTUI(a app.App, stdout io.Writer) error {
	return runTUIWith(a, stdout, isTerminal(stdout), func(m tea.Model) error {
		_, err := tea.NewProgram(m, programOptions(stdout, os.Getenv)...).Run()
		return err
	})
}

// programOptions are the Bubble Tea options of the TUI. The mouse is captured
// for wheel scrolling, which disables native text selection (shift-drag still
// works in most terminals); BLUEPRINT_NO_MOUSE=1 leaves the mouse alone
// (0 and false count as unset).
func programOptions(stdout io.Writer, getenv func(string) string) []tea.ProgramOption {
	opts := []tea.ProgramOption{tea.WithOutput(stdout), tea.WithAltScreen()}
	switch strings.ToLower(strings.TrimSpace(getenv("BLUEPRINT_NO_MOUSE"))) {
	case "", "0", "false":
		opts = append(opts, tea.WithMouseCellMotion())
	}
	return opts
}

// isTerminal reports whether w is a terminal.
func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(f.Fd())
}

// runTUIWith runs the TUI through program. On a terminal the window title is
// saved before and restored after, on every way out (quit, error, panic);
// otherwise no escape sequences are written. A terminal without a title stack
// (macOS Terminal.app) ignores both and keeps the last title we set.
func runTUIWith(a app.App, stdout io.Writer, titles bool, program func(tea.Model) error) error {
	m, err := ui.New(a)
	if err != nil {
		return err
	}
	if titles {
		ui.PushTitle(stdout)
		defer ui.RestoreTitle(stdout)
	}
	return program(m)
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
		sayf(stdout, "%s\t%s\n", w.Name, w.Description)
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
	quiet := fs.Bool("quiet", false, "no step progress on stderr")
	fs.BoolVar(quiet, "q", false, "same as --quiet")
	params := paramFlags{}
	fs.Var(params, "p", "param key=value (repeatable)")
	runName := fs.String("name", "", "name of this run (overrides the workflow's run_name)")
	pos, code, done := parseInterspersed(fs, args, stderr)
	if done {
		return code
	}
	if len(pos) != 1 {
		sayln(stderr, "usage: blueprint run <workflow> [-p k=v]... [--name n] [--json] [--quiet]")
		return 2
	}
	name := pos[0]
	return runAndReport(*asJSON, *quiet, stdout, stderr, func(push func(store.Run)) (store.Run, error) {
		return a.RunWith(ctx, name, params, push, app.WithName(*runName))
	})
}

// cmdResume continues a stopped, failed or stale run from its saved steps.
func cmdResume(ctx context.Context, a app.App, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("resume", flag.ContinueOnError)
	fix := fs.Bool("fix", false, "continue with the workflow as edited since the run")
	asJSON := fs.Bool("json", false, "print JSON")
	quiet := fs.Bool("quiet", false, "no step progress on stderr")
	fs.BoolVar(quiet, "q", false, "same as --quiet")
	pos, code, done := parseInterspersed(fs, args, stderr)
	if done {
		return code
	}
	if len(pos) != 1 {
		sayln(stderr, "usage: blueprint resume <run-id> [--fix] [--json] [--quiet]")
		return 2
	}
	return runAndReport(*asJSON, *quiet, stdout, stderr, func(push func(store.Run)) (store.Run, error) {
		if *fix {
			return a.ResumeFix(ctx, pos[0], push)
		}
		return a.Resume(ctx, pos[0], push)
	})
}

// runAndReport runs begin with progress output and prints the result. It
// returns the exit code: 2 if the run never started, 1 if it failed or was stopped.
func runAndReport(asJSON, quiet bool, stdout, stderr io.Writer, begin func(push func(store.Run)) (store.Run, error)) int {
	push, wait := asyncUpdates(runUpdates(stderr, asJSON || quiet))
	r, err := begin(push)
	wait()          // all progress is printed before the result
	if r.ID == "" { // never started: unknown workflow, bad params, load error
		sayln(stderr, "error:", err)
		return 2
	}
	for _, w := range r.Warnings {
		sayln(stderr, "warning:", clean(w))
	}
	if asJSON {
		_ = printJSON(stdout, r)
	} else {
		printRun(stdout, r)
	}
	if err != nil {
		sayln(stderr, "error:", err)
		return 1
	}
	return 0
}

func printRun(w io.Writer, r store.Run) {
	sayf(w, "run %s: %s\n", r.ID, r.Status)
	if r.Name != "" {
		sayf(w, "name: %s\n", clean(r.Name))
	}
	for _, row := range r.Rows() {
		note := ""
		if row.Step.Max > 0 {
			note = fmt.Sprintf(" (%d/%d iterations)", len(row.Step.Iterations), row.Step.Max)
		}
		sayf(w, "  %s%-8s %s%s\n", strings.Repeat("  ", row.Depth), row.Step.Status, row.Step.ID, note)
	}
}

func cmdRuns(a app.App, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("runs", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print JSON")
	names := fs.Bool("names", false, "add the run name as a trailing column")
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
		// three columns, as before; with --names a fourth, trailing one holds the
		// name (always present, empty without a name, so rows are never ragged).
		// Names are sanitized when a run is loaded (store.Run.Normalize).
		if *names {
			sayf(stdout, "%s\t%s\t%s\t%s\n", r.ID, r.Workflow, r.Status, r.Name)
		} else {
			sayf(stdout, "%s\t%s\t%s\n", r.ID, r.Workflow, r.Status)
		}
	}
	return 0
}

func cmdResult(a app.App, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("result", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print the parsed data (steps with output_format) as JSON")
	pos, code, done := parseInterspersed(fs, args, stderr)
	if done {
		return code
	}
	if len(pos) < 1 || len(pos) > 2 {
		sayln(stderr, "usage: blueprint result <run-id> [step] [--json]")
		return 2
	}
	step := ""
	if len(pos) == 2 {
		step = pos[1]
	}
	out, data, err := a.ResultData(pos[0], step)
	if err != nil {
		return report(stderr, err)
	}
	if !*asJSON {
		say(stdout, out)
		return 0
	}
	if data == nil {
		return report(stderr, errors.New(noDataReason(a, pos[0], step)))
	}
	b, err := json.Marshal(data)
	if err != nil {
		return report(stderr, err)
	}
	sayln(stdout, string(b))
	return 0
}

// progressPrinter reports step starts, live output and step ends on w. It
// works on the run snapshots, so it needs no other hook in the engine.
//
// Steps are tracked by their row path, not by position: loop iterations add
// rows, so an index or a bare step id would mix up the iterations. Output is
// shown line by line; a trailing partial line is held back until it is
// completed or the step ends. A step's output is a growing prefix of its final
// output (see engine.liveOutput), so only the offset has to be remembered. The
// live output is capped, the final one is not: when the cap was hit, the rest
// is printed when the step ends. If the invariant is ever violated the offset is
// clamped, never out of range. Output of input/approve steps is not printed.
func progressPrinter(w io.Writer) func(store.Run) {
	type seen struct {
		started bool
		printed int // bytes of output already shown
		done    bool
	}
	state := map[string]*seen{}
	return func(r store.Run) {
		for _, row := range r.Rows() {
			s := row.Step
			st := state[row.Path]
			if st == nil {
				st = &seen{}
				state[row.Path] = st
			}
			if st.done || s.Status == store.Pending || s.Status == store.Waiting {
				continue
			}
			// A step that is already over without a start time never ran
			// (skipped, or failed before it began): only its end line is shown.
			if !st.started {
				st.started = true
				// Gates are not "run": Started is when the question was asked, so
				// they get no start marker (the question is announced separately)
				// and no duration, only their end line.
				if s.Kind == "" && (s.Status == store.Running || !s.Started.IsZero()) {
					sayf(w, "▶ %s%s\n", clean(s.ID), describe(s))
				}
			}
			out := s.Output
			if s.Kind != "" { // input/approve: the output is the user's answer, never echoed
				out = ""
			}
			if len(out) < st.printed { // cannot happen with a prefix; do not slice out of range
				st.printed = len(out)
			}
			end := len(out)
			finished := s.Status != store.Running
			if !finished { // show complete lines only
				end = st.printed + strings.LastIndexByte(out[st.printed:], '\n') + 1
				if end < st.printed {
					end = st.printed // no newline: LastIndexByte is -1
				}
			}
			if end > st.printed {
				for _, l := range strings.Split(strings.TrimSuffix(out[st.printed:end], "\n"), "\n") {
					sayf(w, "  %s │ %s\n", clean(s.ID), clean(l))
				}
				st.printed = end
			}
			if finished {
				st.done = true
				sayf(w, "%s %s%s\n", stepIcon(s.Status), clean(s.ID), stepDuration(s))
			}
		}
	}
}

// describe is the step's rendered description as " — text", or "".
func describe(s store.StepResult) string {
	if s.Description == "" {
		return ""
	}
	return " — " + clean(s.Description)
}

// clean drops control characters (ESC, BEL, CR, C1 ...) except newline and
// tab, so that the output of a step cannot move the cursor, change the window
// title or otherwise drive the user's terminal.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\t' && r != '\n' && (unicode.IsControl(r) || r == '\u2028' || r == '\u2029') {
			return -1
		}
		return r
	}, s)
}

// stepIcon marks how a finished step ended; unknown statuses get a neutral mark.
func stepIcon(status string) string {
	switch status {
	case store.Success:
		return "✓"
	case store.Failed:
		return "✗"
	case store.Skipped:
		return "–"
	}
	return "•"
}

// stepDuration is the step's run time as " (1.2s)", or "" when unknown (it
// never ran, or the run was stored before Started/Ended were recorded).
func stepDuration(s store.StepResult) string {
	if s.Kind != "" { // a gate's Started/Ended bound the wait for the answer, not a run
		return ""
	}
	if s.Started.IsZero() || s.Ended.IsZero() || s.Ended.Before(s.Started) {
		return ""
	}
	return fmt.Sprintf(" (%s)", s.Ended.Sub(s.Started).Round(100*time.Millisecond))
}

// runUpdates returns the OnUpdate callback of `run`. For every snapshot the
// progress is printed first and the "waiting" announcement after it, so the
// question always comes after the output that led to it. With quiet or json
// there is no progress; the announcement stays, since a human has to answer.
func runUpdates(stderr io.Writer, quiet bool) func(store.Run) {
	announce := announceWaiting(stderr)
	if quiet {
		return announce
	}
	progress := progressPrinter(stderr)
	return func(r store.Run) {
		progress(r)
		announce(r)
	}
}

// asyncUpdates moves handle off the caller's goroutine. The engine requires
// OnUpdate not to block (a slow consumer would stall the running command's
// output pipe), but writing to stderr can block, e.g. on a full pipe. push
// only queues; the queue is unbounded, so nothing is dropped (a dropped
// "waiting" snapshot would mean an unannounced question). wait returns once
// everything pushed so far was handled; call it after the run ended.
func asyncUpdates(handle func(store.Run)) (push func(store.Run), wait func()) {
	var (
		mu     sync.Mutex
		queue  []store.Run
		closed bool
	)
	sig := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			<-sig
			mu.Lock()
			batch, final := queue, closed
			queue = nil
			mu.Unlock()
			for _, r := range batch {
				handle(r)
			}
			if final {
				return
			}
		}
	}()
	notify := func() {
		select {
		case sig <- struct{}{}:
		default:
		}
	}
	push = func(r store.Run) {
		mu.Lock()
		queue = append(queue, r)
		mu.Unlock()
		notify()
	}
	wait = func() {
		mu.Lock()
		closed = true
		mu.Unlock()
		notify()
		<-done
	}
	return push, wait
}

// announceWaiting tells the user on stderr when a step starts waiting for an answer.
func announceWaiting(stderr io.Writer) func(store.Run) {
	announced := map[string]bool{} // step id + question of the gates already announced
	return func(r store.Run) {
		now := map[string]bool{}
		for _, w := range r.WaitingSteps() {
			key := w.ID + "\x00" + w.Question
			now[key] = true
			if announced[key] {
				continue
			}
			hint := fmt.Sprintf("blueprint answer %s %s <text>", r.ID, w.ID)
			if w.Kind == "approve" {
				hint = fmt.Sprintf("blueprint answer %s %s [comment]   (add --reject to reject)", r.ID, w.ID)
			}
			sayf(stderr, "waiting for %s in step %q:\n%s\nanswer with: %s\n", w.Kind, clean(w.ID), clean(w.Question), hint)
		}
		announced = now
	}
}

func cmdPending(a app.App, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("pending", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print JSON")
	names := fs.Bool("names", false, "add the run name as a trailing column")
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
		// the five columns are unchanged; with --names the name is a sixth,
		// trailing one (always present, empty without a name)
		line := fmt.Sprintf("%s\t%s\t%s\t%s\t%s", p.RunID, p.Step, p.Kind, p.Workflow, strings.ReplaceAll(strings.TrimSpace(p.Question), "\n", " ⏎ "))
		if *names {
			line += "\t" + p.Name // sanitized when the run was loaded
		}
		sayln(stdout, line)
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
		sayln(stderr, "usage: blueprint answer <run-id> <step> [text...] [--reject]")
		return 2
	}
	ans := store.Answer{Text: strings.Join(pos[2:], " "), Approved: !*reject}
	if err := a.Answer(pos[0], pos[1], ans); err != nil {
		return report(stderr, err)
	}
	sayf(stdout, "answered %s in run %s\n", pos[1], pos[0])
	return 0
}

// noDataReason says why a step has no parsed data: it did not declare
// output_format, or it did but has no data (failed, skipped or not run).
func noDataReason(a app.App, runID, step string) string {
	s, err := a.ResultStep(runID, step)
	if err != nil {
		return "step has no parsed data"
	}
	if s.Status == store.Success {
		return "step has no parsed data (set output_format: json)"
	}
	return fmt.Sprintf("step has no parsed data: the step is %s (a step with output_format: json has data only once it succeeded)", s.Status)
}

// say, sayf and sayln print to the terminal. A failed write to stdout/stderr
// (closed pipe, vanished terminal) has no other place to be reported, so these
// helpers are the one place where it is dropped on purpose.
func say(w io.Writer, a ...any) { _, _ = fmt.Fprint(w, a...) }

func sayf(w io.Writer, format string, a ...any) { _, _ = fmt.Fprintf(w, format, a...) }

func sayln(w io.Writer, a ...any) { _, _ = fmt.Fprintln(w, a...) }
