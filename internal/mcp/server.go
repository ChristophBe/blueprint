// Package mcp exposes dev-flow to AI tools as an MCP server.
package mcp

import (
	"context"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristophBe/dev-flow/internal/app"
	"github.com/ChristophBe/dev-flow/internal/store"
	"github.com/ChristophBe/dev-flow/internal/workflow"
)

type (
	noInput struct{}
	runIn   struct {
		Workflow string            `json:"workflow" jsonschema:"workflow name"`
		Params   map[string]string `json:"params,omitempty" jsonschema:"workflow params"`
	}
	resultIn struct {
		RunID string `json:"run_id" jsonschema:"run id"`
		Step  string `json:"step,omitempty" jsonschema:"step id, default last step"`
	}
	resultOut struct {
		Output string `json:"output"`
	}
)

// NewServer builds the MCP server. Workflows and runs are recursive types
// (loops) that the SDK cannot turn into a JSON schema, so the tools returning
// them use `any` (structured content without an output schema).
// Failed workflow runs are returned as data
// (status "failed"), not as protocol errors, so the AI can read what went wrong.
func NewServer(a app.App) *sdk.Server {
	s := sdk.NewServer(&sdk.Implementation{Name: "dev-flow", Version: "0.1.0"}, nil)

	sdk.AddTool(s, &sdk.Tool{Name: "list_workflows", Description: "List the project's workflow templates"},
		func(_ context.Context, _ *sdk.CallToolRequest, _ noInput) (*sdk.CallToolResult, any, error) {
			ws, err := a.Workflows()
			return nil, map[string][]workflow.Workflow{"workflows": ws}, err
		})

	sdk.AddTool(s, &sdk.Tool{Name: "run_workflow", Description: "Run a workflow to completion and return the run with all step results"},
		func(ctx context.Context, _ *sdk.CallToolRequest, in runIn) (*sdk.CallToolResult, any, error) {
			run, err := a.Run(ctx, in.Workflow, in.Params, nil)
			if run.ID != "" {
				return nil, run, nil // failed runs are reported in run.status/run.error
			}
			return nil, run, err
		})

	sdk.AddTool(s, &sdk.Tool{Name: "list_runs", Description: "List stored workflow runs, newest first"},
		func(_ context.Context, _ *sdk.CallToolRequest, _ noInput) (*sdk.CallToolResult, any, error) {
			runs, err := a.Runs()
			return nil, map[string][]store.Run{"runs": runs}, err
		})

	sdk.AddTool(s, &sdk.Tool{Name: "get_result", Description: "Get the stored output of a step of a run"},
		func(_ context.Context, _ *sdk.CallToolRequest, in resultIn) (*sdk.CallToolResult, resultOut, error) {
			out, err := a.Result(in.RunID, in.Step)
			return nil, resultOut{Output: out}, err
		})
	return s
}

// Serve runs the server on stdin/stdout until the client disconnects.
func Serve(ctx context.Context, a app.App) error {
	return NewServer(a).Run(ctx, &sdk.StdioTransport{})
}
