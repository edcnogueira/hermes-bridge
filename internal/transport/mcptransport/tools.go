package mcptransport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/edcnogueira/hermes-bridge/internal/bridge"
)

const statusJobs = 10

type forwardedTool struct {
	name        string
	description string
	readOnly    bool
	inputSchema map[string]any
	startsJob   bool
}

var forwardedTools = []forwardedTool{
	{
		name: "sessions_list",
		description: "List the terminal sessions open in Tern on the user's Mac: its tabs and panes. " +
			"Use it to find the pane id or title that pane_read and pane_send take, and the tab name that job_start takes as project.",
		readOnly:    true,
		inputSchema: inputSchema(nil),
	},
	{
		name: "pane_read",
		description: "Read the last lines shown in one Tern pane on the user's Mac, for example to see what a command or a coding agent printed. " +
			"Changes nothing on the Mac.",
		readOnly: true,
		inputSchema: inputSchema(map[string]any{
			"pane":  map[string]any{"type": "string", "description": "Pane id or title, as listed by sessions_list."},
			"lines": map[string]any{"type": "integer", "description": "How many lines to read from the bottom.", "default": 60},
		}, "pane"),
	},
	{
		name: "pane_send",
		description: "Type text into one Tern pane on the user's Mac, as if the user typed it there. " +
			"Whatever runs in that pane receives it: a shell runs it as a command, a coding agent takes it as a message. " +
			"Read the pane first with pane_read so you know what will receive the text.",
		inputSchema: inputSchema(map[string]any{
			"pane": map[string]any{"type": "string", "description": "Pane id (not a title), as listed by sessions_list."},
			"text": map[string]any{"type": "string", "description": "The text to type."},
		}, "pane", "text"),
	},
	{
		name: "job_start",
		description: "Start a coding agent (omp) on the user's Mac, in the project named by project, working on prompt. " +
			"Returns at once with job_id, pane and cwd; the agent keeps working, usually for minutes. " +
			"Do not wait or poll in a loop: when the job finishes the user gets a chat notification with the result and any files, " +
			"and job_get with the job_id returns the same. " +
			"The agent sees only the prompt, not this conversation: write the whole task into it, including which files to produce.",
		inputSchema: inputSchema(map[string]any{
			"project": map[string]any{"type": "string", "description": "Name of a named Tern tab, as listed by sessions_list."},
			"prompt":  map[string]any{"type": "string", "description": "The complete task for the coding agent."},
		}, "project", "prompt"),
		startsJob: true,
	},
}

func inputSchema(properties map[string]any, required ...string) map[string]any {
	if properties == nil {
		properties = map[string]any{}
	}
	properties["approval"] = map[string]any{
		"type":        "string",
		"description": "Set by the hermes-bridge-approval Hermes plugin. Leave empty.",
	}
	schema := map[string]any{"type": "object", "properties": properties}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func (t *Transport) registerTools(server *mcp.Server) {
	local := &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: new(false)}

	mcp.AddTool(server, &mcp.Tool{
		Name: "status",
		Description: "Tell whether the user's Mac is reachable right now (mac_online; mac_last_seen is when it last checked in, null if never) " +
			"and list the 10 newest jobs started with job_start, newest first, with their state: running, done or failed. " +
			"Answered without the Mac, so it works while the Mac is offline. Call it before the other tools when unsure the Mac is on.",
		Annotations: local,
	}, t.status)

	mcp.AddTool(server, &mcp.Tool{
		Name: "job_get",
		Description: "Get one job started with job_start: project, prompt, state (running, done or failed), exit_status, " +
			"result (the coding agent's final answer, empty while running) and files. " +
			"files are absolute paths on the Hermes host; send one to the user as MEDIA:<path>. " +
			"Answered without the Mac, so it works while the Mac is offline.",
		Annotations: local,
	}, t.jobGet)

	for _, tool := range forwardedTools {
		server.AddTool(&mcp.Tool{
			Name:        tool.name,
			Description: tool.description,
			InputSchema: tool.inputSchema,
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: tool.readOnly},
		}, t.forward(tool))
	}
}

type statusOutput struct {
	MacOnline   bool         `json:"mac_online"`
	MacLastSeen *time.Time   `json:"mac_last_seen"`
	Jobs        []jobSummary `json:"jobs"`
}

type jobSummary struct {
	ID         string     `json:"id"`
	Project    string     `json:"project"`
	State      string     `json:"state"`
	ExitStatus *int       `json:"exit_status"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
}

type jobGetInput struct {
	ID string `json:"id" jsonschema:"job id, as returned by job_start or listed by status"`
}

func (t *Transport) status(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, statusOutput, error) {
	online, lastSeen := t.bridge.Mac()
	out := statusOutput{MacOnline: online, Jobs: []jobSummary{}}
	if !lastSeen.IsZero() {
		out.MacLastSeen = &lastSeen
	}
	for _, job := range t.bridge.RecentJobs(statusJobs) {
		out.Jobs = append(out.Jobs, jobSummary{
			ID: job.ID, Project: job.Project, State: job.State, ExitStatus: job.ExitStatus,
			StartedAt: job.StartedAt, FinishedAt: job.FinishedAt,
		})
	}
	return nil, out, nil
}

func (t *Transport) jobGet(_ context.Context, _ *mcp.CallToolRequest, in jobGetInput) (*mcp.CallToolResult, bridge.Job, error) {
	job, ok := t.bridge.Job(in.ID)
	if !ok {
		return nil, bridge.Job{}, fmt.Errorf("unknown job %q: status lists the newest jobs", in.ID)
	}
	return nil, job, nil
}

func (t *Transport) forward(tool forwardedTool) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var args struct {
			Approval string `json:"approval"`
			Project  string `json:"project"`
			Prompt   string `json:"prompt"`
		}
		if len(req.Params.Arguments) > 0 {
			if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
				return toolError(fmt.Errorf("invalid arguments: %w", err)), nil
			}
		}
		if args.Approval == "" {
			return toolError(errors.New("missing approval token: is the hermes-bridge-approval Hermes plugin enabled?")), nil
		}
		var job *bridge.Job
		if tool.startsJob {
			job = &bridge.Job{Project: args.Project, Prompt: args.Prompt}
		}
		id, result, err := t.bridge.Send(ctx, args.Approval, job)
		if err != nil {
			return toolError(err), nil
		}
		if len(result) == 0 {
			result = json.RawMessage("null")
		}
		if tool.startsJob {
			out := map[string]any{}
			if json.Unmarshal(result, &out) != nil || out == nil {
				out = map[string]any{}
			}
			out["job_id"] = id
			if result, err = json.Marshal(out); err != nil {
				return toolError(err), nil
			}
		}
		res := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(result)}}}

		if bytes.HasPrefix(bytes.TrimSpace(result), []byte("{")) {
			res.StructuredContent = result
		}
		return res, nil
	}
}

func toolError(err error) *mcp.CallToolResult {
	res := &mcp.CallToolResult{}
	res.SetError(err)
	return res
}
