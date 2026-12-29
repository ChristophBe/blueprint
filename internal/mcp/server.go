// Package mcp exposes blueprint to AI tools as an MCP server.
package mcp

import (
	"context"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristophBe/blueprint/internal/app"
	"github.com/ChristophBe/blueprint/internal/store"
	"github.com/ChristophBe/blueprint/internal/workflow"
)

type (
	noInput struct{}
	runIn   struct {
		Workflow string            `json:"workflow" jsonschema:"workflow name"`
		Params   map[string]string `json:"params,omitempty" jsonschema:"workflow params"`
		Name     string            `json:"name,omitempty" jsonschema:"name of this run to tell runs apart (overrides the workflow's run_name)"`
	}
	runIDIn struct {
		RunID string `json:"run_id" jsonschema:"run id"`
	}
	resumeIn struct {
		RunID string `json:"run_id" jsonschema:"run id"`
		Fix   bool   `json:"fix,omitempty" jsonschema:"continue with the workflow as it is now after it was edited; finished steps must be unchanged"`
	}
	resultIn struct {
		RunID string `json:"run_id" jsonschema:"run id"`
		Step  string `json:"step,omitempty" jsonschema:"step id, default last step"`
	}
	resultOut struct {
		Output string `json:"output"`
		// Data is the parsed output of a step with output_format. It is always
		// returned when the step has data and omitted otherwise (no
		// output_format, skipped or failed step): omitted means "no data".
		Data any `json:"data,omitempty"`
	}
	answerIn struct {
		RunID  string `json:"run_id" jsonschema:"run id"`
		Step   string `json:"step" jsonschema:"id of the waiting step, see list_pending"`
		Text   string `json:"text,omitempty" jsonschema:"the answer of an input step, or the comment of an approve step"`
		Reject bool   `json:"reject,omitempty" jsonschema:"reject an approve step (default: approve)"`
	}
	answerOut struct {
		Answered bool `json:"answered"`
	}
)

// NewServer builds the MCP server. Workflows and runs are recursive types
// (loops) that the SDK cannot turn into a JSON schema, so the tools returning
// them use `any` (structured content without an output schema).
// Failed workflow runs are returned as data (status "failed"), not as protocol
// errors, so the AI can read what went wrong. Runs live as long as ctx.
func NewServer(ctx context.Context, a app.App) *sdk.Server {
	s := sdk.NewServer(&sdk.Implementation{Name: "blueprint", Version: "0.1.0"}, nil)

	sdk.AddTool(s, &sdk.Tool{Name: "list_workflows", Description: "List the project's workflow templates"},
		func(_ context.Context, _ *sdk.CallToolRequest, _ noInput) (*sdk.CallToolResult, any, error) {
			ws, err := a.Workflows()
			return nil, map[string][]workflow.Workflow{"workflows": ws}, err
		})

	sdk.AddTool(s, &sdk.Tool{Name: "run_workflow", Description: "Start a workflow and return its run once it has finished or a step waits for a human answer " +
		"(status running + a step with status waiting: see list_pending and answer_step). The run continues in the background; poll it with get_run."},
		func(_ context.Context, _ *sdk.CallToolRequest, in runIn) (*sdk.CallToolResult, any, error) {
			run, err := startRun(ctx, a, in.Workflow, in.Name, in.Params)
			return nil, run, err
		})

	sdk.AddTool(s, &sdk.Tool{Name: "resume_run", Description: "Continue a stopped, failed or stale run from its saved steps. " +
		"Finished steps are kept; the first unfinished step and the ones after it run again. Set fix after editing the workflow file to fix the failed step: " +
		"steps that finished must be unchanged, later ones may change. Returns like run_workflow."},
		func(_ context.Context, _ *sdk.CallToolRequest, in resumeIn) (*sdk.CallToolResult, any, error) {
			run, err := follow(ctx, func(push func(store.Run)) (store.Run, error) {
				if in.Fix {
					return a.ResumeFix(ctx, in.RunID, push)
				}
				return a.Resume(ctx, in.RunID, push)
			})
			return nil, run, err
		})

	sdk.AddTool(s, &sdk.Tool{Name: "get_run", Description: "Get one run with all step results"},
		func(_ context.Context, _ *sdk.CallToolRequest, in runIDIn) (*sdk.CallToolResult, any, error) {
			run, err := a.Get(in.RunID)
			return nil, run, err
		})

	sdk.AddTool(s, &sdk.Tool{Name: "list_runs", Description: "List stored workflow runs, newest first"},
		func(_ context.Context, _ *sdk.CallToolRequest, _ noInput) (*sdk.CallToolResult, any, error) {
			runs, err := a.Runs()
			return nil, map[string][]store.Run{"runs": runs}, err
		})

	sdk.AddTool(s, &sdk.Tool{Name: "get_result", Description: "Get the stored output of a step of a run"},
		func(_ context.Context, _ *sdk.CallToolRequest, in resultIn) (*sdk.CallToolResult, resultOut, error) {
			out, data, err := a.ResultData(in.RunID, in.Step)
			return nil, resultOut{Output: out, Data: data}, err
		})

	sdk.AddTool(s, &sdk.Tool{Name: "list_pending", Description: "List steps that wait for a human answer (input or approve)"},
		func(_ context.Context, _ *sdk.CallToolRequest, _ noInput) (*sdk.CallToolResult, any, error) {
			ps, err := a.Pending()
			if ps == nil {
				ps = []app.Pending{}
			}
			return nil, map[string][]app.Pending{"pending": ps}, err
		})

	sdk.AddTool(s, &sdk.Tool{Name: "answer_step", Description: "Answer a waiting input/approve step. Only do this with the user's answer; " +
		"never approve a gate on your own."},
		func(_ context.Context, _ *sdk.CallToolRequest, in answerIn) (*sdk.CallToolResult, answerOut, error) {
			err := a.Answer(in.RunID, in.Step, store.Answer{Text: in.Text, Approved: !in.Reject})
			return nil, answerOut{Answered: err == nil}, err
		})
	return s
}

// startRun runs a workflow in the background (until ctx ends) and returns its
// latest state once it has finished or a step waits for an answer.
func startRun(ctx context.Context, a app.App, name, runName string, params map[string]string) (store.Run, error) {
	return follow(ctx, func(push func(store.Run)) (store.Run, error) {
		return a.RunWith(ctx, name, params, push, app.WithName(runName))
	})
}

// follow runs begin in the background and returns the latest state it pushed
// once the run has finished or a step waits for an answer. begin returns a
// zero run when the run never started.
func follow(ctx context.Context, begin func(push func(store.Run)) (store.Run, error)) (store.Run, error) {
	events := make(chan store.Run, 64)
	startErr := make(chan error, 1)
	go func() {
		defer close(events)
		run, err := begin(func(r store.Run) {
			select {
			case events <- r:
			case <-ctx.Done():
			}
		})
		if run.ID == "" && err != nil { // never started: unknown workflow, bad params
			startErr <- err
		}
	}()
	var last store.Run
	for {
		select {
		case r, ok := <-events:
			if !ok {
				select {
				case err := <-startErr:
					return store.Run{}, err
				default:
					return last, nil
				}
			}
			last = r
			if _, waiting := r.Waiting(); waiting {
				go func() { // keep the run flowing; nobody listens anymore
					for range events {
					}
				}()
				return last, nil
			}
		case <-ctx.Done():
			return last, ctx.Err()
		}
	}
}

// Serve runs the server on stdin/stdout until the client disconnects.
func Serve(ctx context.Context, a app.App) error {
	return NewServer(ctx, a).Run(ctx, &sdk.StdioTransport{})
}
