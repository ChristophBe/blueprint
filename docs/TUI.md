# The TUI

Keyboard-first, built with Bubble Tea and `bubbles` (viewport, textarea, textinput, help/key).
Only the mouse wheel is used (to scroll). Bubble Tea has no wheel-only mouse mode, so the program
captures the mouse: to select and copy text, hold `shift` (`option` in some macOS terminals) while
dragging. Set `BLUEPRINT_NO_MOUSE=1` (`0`/`false` count as unset) to not capture the mouse at all (no wheel scrolling, native
selection). Code: `internal/ui`.

## Layout

```
┌ runs ─────────┬ steps ───────────────────┬ output: <step> ───────────┐
│ ? develop …   │ ✓ preflight       0.8s   │ scrollable, tails live    │
│ ● heal    12s │ ● plan_loop ↻1/3         │ output                    │
│ ✓ example     │   ? approve_plan         │                           │
├───────────────┴──────────────────────────┴───────────────────────────┤
│ status: run status · N/M steps · elapsed          ⚠ 1 run needs answer │
│ help: keys of the focused pane or overlay                              │
└───────────────────────────────────────────────────────────────────────┘
```

| Width | Layout |
|---|---|
| ≥ 100 | runs \| steps \| output |
| 60–99 | runs \| detail (steps over output) |
| < 60 | one pane at a time, `tab` cycles |

Minimum size is 20×8; `View()` always has exactly `height` lines of at most `width` cells.
Meaning is never carried by colour alone: statuses have an icon and a word, the focused pane
is marked `▶` and reversed. `NO_COLOR` is respected (lipgloss).

## Focus

One pane has the focus (runs → steps → output). `tab` / `shift+tab` cycle it, `h`/`l` or
`←`/`→` move it. `j`/`k`/arrows act in the focused pane. The help bar shows the keys of the
focused pane, or of the open overlay. Overlays are modal and get all keys; `esc` closes them.

## Flows

1. **Start a workflow** – `n` (or `/` outside the runs pane) opens the *palette*: filter (exact →
   prefix → substring → letters in order), a preview of description and params on the right. `enter`
   starts a workflow without params at once, otherwise opens the form.
2. **Param form** – all params at once; `*` = required, defaults are shown as placeholder (empty = the
   default). Params with `multiline: true` (or a default containing a newline) are multi-line; the name does not matter.
   Keys in text fields (form, palette filter, gate answer) are typed, never commands. `tab`/`shift+tab` (or ↑/↓ in one-line fields) move,
   `ctrl+s` or `enter` on the last one-line field runs, `esc` goes back to the palette (its state is
   kept). Errors (`<param> is required`) are shown next to the field.
3. **Watch a run** – the steps cursor follows the active step (`⇣ following`) until you move it; `f`
   follows again. The output tails live output while it is scrolled to the bottom. `enter` on steps or
   output toggles full screen (`esc` back). `space` collapses/expands loops and parallel steps.
4. **Answer a gate** – when the selected run waits, the *gate dock* opens with the question in a
   scrollable viewport (`pgup`/`pgdn`, wheel) and the answer area:
   - `input`: multi-line text; `enter`/`ctrl+s` sends, `alt+enter` newline; empty = the step's default.
   - `approve`: `a` approves, `r` asks for feedback and rejects (`enter`/`ctrl+s` sends, `esc` back).
   - "k of N waiting" and `]`/`[` (`alt+]`/`alt+[` while typing) jump between waiting runs.
   - `esc` closes the dock (the run keeps waiting, `?` stays in the sidebar and `⚠` in the status
     bar); `a` reopens it. A new question opens it again by itself.
   - A gate in a called workflow is answered on the child run.
5. **Manage runs** – `x` cancel (asks first; the run ends `stopped` and can be resumed later with `R`), `r` rerun
   (form prefilled with the run's params), `R` resume a `stopped` or dead run, or a `failed` one
   whose defers have not run, from its saved steps (same run, same worktree and vars; a refused
   resume is explained in the notice line and changes nothing; other runs are ignored),
   `/` (runs pane) filters by name, `s` cycles the status filter all → running → waiting → failed → success → stopped.
6. **Quit** – `ctrl+c` or `q`; asks first while runs are live (`ctrl+c` again or `y` confirms) and
   then cancels them.

## Keys

| Key | Where | Action |
|---|---|---|
| `tab` / `shift+tab`, `h`/`l`, `←`/`→` | panes | move the focus |
| `j`/`k`, `↑`/`↓` | runs / steps / output | select run, select step, scroll |
| `pgup`/`pgdn`, `ctrl+u`/`ctrl+d` | output (and steps) | scroll a page |
| `g`/`G`, `home`/`end` | focused pane | top / bottom |
| `enter` | runs / steps / output | focus steps / full-screen output |
| `space` | steps | collapse / expand |
| `f` | steps / output | follow the running step |
| `n`, `/` | panes | workflow palette (`/` filters in the runs pane) |
| `r`, `R`, `x` / `ctrl+x`, `s` | panes | rerun, resume, cancel, status filter |
| `a`, `]`, `[` | panes | reopen gate dock, next / previous waiting run |
| `?` | panes | full help |
| `q`, `ctrl+c` | everywhere (`q` is typed in text fields; `ctrl+c` always quits) | quit (confirm if runs are live) |
| `ctrl+s` | form, gate | run / send |
| `enter`, `alt+enter` | gate | send / newline |
| `a`, `r` | approve gate | approve / reject with feedback |
| `esc` | overlays, full screen | close / back |

The bindings live in `internal/ui/keys.go`; the handlers, the help bar and `?` read the same set.
