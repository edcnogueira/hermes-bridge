package mcptransport

import (
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/edcnogueira/hermes-bridge/internal/bridge"
	"github.com/edcnogueira/hermes-bridge/internal/transport"
)

const instructions = `Remote control of the user's Mac through Tern, the terminal app where their projects and coding agents run. The Mac connects to this server from outside, so it may be offline (asleep, closed, no network).

status and job_get are answered here and always work. Every other tool runs on the Mac: while the Mac is offline it fails at once with "Mac offline", and nothing is sent or queued for later. Call status when unsure whether the Mac is reachable, and tell the user when it is not instead of retrying.

Looking and typing: sessions_list shows the open Tern tabs and panes, pane_read returns the last lines of one pane, pane_send types text into one pane.

Delegating work: job_start runs a coding agent (omp) in one project (a named Tern tab) with the prompt you write, and returns at once with a job_id while the agent keeps working, usually for minutes. Do not wait for it or poll in a loop. When the job finishes, the user gets a chat notification with the result and any files it produced; job_get returns the same on request, and status lists the newest jobs.

Files listed by job_get are absolute paths on the Hermes host, already copied from the Mac. Deliver one to the user as MEDIA:<path>.

Every tool that runs on the Mac has an approval argument. Leave it empty: the hermes-bridge-approval plugin fills it in, asking the user first when the tool changes something. Never write a value yourself.`

type Options struct {
	Version string
}

type Transport struct {
	bridge  *bridge.Bridge
	version string
}

func New(b *bridge.Bridge, opts Options) *Transport {
	return &Transport{bridge: b, version: opts.Version}
}

func (t *Transport) Server() *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{
		Name:    "hermes-bridge",
		Title:   "Tern on the user's Mac",
		Version: t.version,
	}, &mcp.ServerOptions{Instructions: instructions})
	t.registerTools(server)
	return server
}

func (t *Transport) HTTPHandler(token string) http.Handler {
	server := t.Server()
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", transport.Healthz)
	mux.Handle("/mcp", transport.RequireBearer(token, mcpHandler))
	return mux
}
