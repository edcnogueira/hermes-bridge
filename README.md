# hermes-bridge

Lets [Hermes Agent](https://hermes-agent.nousresearch.com) on a server work with
[Tern](https://stencil.so/tern) on a Mac that sits behind NAT: read what a pane shows, type into one,
and start a coding agent (omp) in a project, getting its summary and files back in the chat.

The Mac only makes outbound HTTPS requests. It runs nothing Hermes did not sign, and Hermes signs a
verb that types or runs something only after the user approves it in the chat.

```mermaid
flowchart LR
  U[You, in Telegram] <--> H[Hermes]
  subgraph Server
    H -- "MCP, 127.0.0.1:8487" --> B[hermes-bridge]
    B -- "hermes send" --> H
    T[cloudflared] --> B
  end
  subgraph Mac
    P[Tern plugin, in the daemon] --> O[tabs, panes, omp]
  end
  P -- "HTTPS long-poll" --> CF[Cloudflare Access] --> T
```

## Parts

| Part | Where | What it does |
| --- | --- | --- |
| `cmd/hermes-bridge` | server, systemd user service | Queue between Hermes and the Mac, job records, uploaded files, notifications |
| `integrations/hermes/hermes-bridge-approval` | server, Hermes plugin | Asks you before write verbs and signs every call for the Mac |
| `integrations/tern/hermes-bridge` | Mac, Tern plugin (host half) | Polls the bridge, verifies the signature, runs the verb in Tern |
| `deploy/` | | Deploy script, systemd unit, Cloudflare tunnel compose file |

The wire format between the three is in [docs/contract.md](docs/contract.md).

## How a call travels

1. Hermes calls an MCP tool, for example `job_start {project, prompt}`.
2. The Hermes plugin sees it first (`pre_tool_call`). For a write verb it shows you the project and the
   whole prompt and waits for your answer. Then it puts a token in the `approval` argument: the verb
   and its arguments, a random id and an expiry 2 minutes ahead, signed with HMAC-SHA256.
3. The bridge queues the token and hands it to the Mac's next poll. It has no signing secret, so it
   can carry a call but not write or change one.
4. The Tern plugin checks the signature, the expiry and that the id was never used, then runs what
   the token says. The plain arguments the bridge saw are ignored.
5. The answer goes back the same way and becomes the tool result.

A job is `omp -p` in a new tab of the project's session, in the project's directory. A project is
a tab you named in Tern (`Session/Tab` when two sessions have a tab of that name). When omp exits,
the plugin uploads every file omp left in the job folder and its `resultado.md`; the bridge stores
them and runs `hermes send`, so the summary and the files arrive in the chat without spending a
model call, mirrored into the conversation so Hermes knows what you got.

## Tools

Hermes sees them as `mcp__tern__<name>`.

| Tool | Runs on | Asks first | What it does |
| --- | --- | --- | --- |
| `status` | bridge | no | Whether the Mac is reachable, and the 10 newest jobs |
| `job_get` | bridge | no | One job: state, exit status, summary, absolute paths of its files |
| `sessions_list` | Mac | no | Sessions, tabs and panes: directory, program, whether it is working, last command and its exit status, and the project names |
| `pane_read` | Mac | no | The last lines a pane shows |
| `pane_send` | Mac | yes | Types text and Enter into a pane, by pane id |
| `job_start` | Mac | yes | Starts omp in a project; returns at once with the job id |

When the Mac is offline (asleep, Tern closed, no network) a forwarded call fails at once with
`Mac offline (last seen ...)`. Nothing waits in a queue to run later.

## Security

Each layer stands on its own:

| Layer | Stops |
| --- | --- |
| Cloudflare Access service token on the public hostname | Anyone without the token, before the request reaches the server |
| Bearer token on the plugin API | A request that got past Access without being the Mac |
| MCP listener on `127.0.0.1` only, with its own bearer | Reaching the tools from outside the server |
| Signed token, checked on the Mac (signature, 2 minute expiry, single use) | A compromised bridge, tunnel or Cloudflare making up, changing or repeating a call |
| Approval in the chat before `pane_send` and `job_start` | A prompt injection making Hermes act on the Mac by itself |
| Jobs only in tabs you named; `pane_send` only by pane id | Running in a directory, or typing into a pane, you did not mean |

What it does not protect: Cloudflare terminates TLS, so it can read prompts and files in transit
(not alter them unnoticed: results are not signed, calls are). Whoever controls the Hermes process
or its `.env` holds the signing secret.

## Configuration

Bridge (flags or env; `hermes-bridge -h` lists the flags):

| Env | Default | Meaning |
| --- | --- | --- |
| `HERMES_BRIDGE_PLUGIN_ADDR` | `127.0.0.1:8486` | Plugin API listener, the one the tunnel publishes |
| `HERMES_BRIDGE_MCP_ADDR` | `127.0.0.1:8487` | MCP listener |
| `HERMES_BRIDGE_PLUGIN_TOKEN` | required, 32+ characters | Bearer of the plugin API |
| `HERMES_BRIDGE_MCP_TOKEN` | required, 32+ characters | Bearer of the MCP listener |
| `HERMES_BRIDGE_DATA_DIR` | `~/.hermes-bridge` | Job records (`jobs/<id>.json`) |
| `HERMES_BRIDGE_FILES_DIR` | `<data dir>/files` | Uploaded files, `<job id>/<name>`. Point it inside a directory your WhatsApp MCP can read to forward files |
| `HERMES_BRIDGE_HERMES_BIN` | `hermes` | Program run for notifications |
| `HERMES_BRIDGE_NOTIFY_TARGET` | `telegram` | `hermes send --to` target; empty turns notifications off |
| `HERMES_BRIDGE_COMMAND_TIMEOUT` | `25s` | How long a tool waits for the Mac's answer |
| `HERMES_BRIDGE_LOG_LEVEL` | `info` | |

Hermes plugin: `HERMES_BRIDGE_APPROVAL_SECRET` (the signing secret) and, when the `mcp_servers`
entry is not named `tern`, `HERMES_BRIDGE_HERMES_SERVER`.

Tern plugin: `config.json` in its data folder (`tern plugin dir`, then `../plugin-data/hermes-bridge`):

```json
{ "url": "https://bridge.example.com", "max_cost_usd": 5 }
```

`max_cost_usd` is the `--max-cost` of each job. Its secrets are generic passwords in the macOS
Keychain: `hermes-bridge-plugin-token`, `hermes-bridge-approval-secret` and, when the hostname is
behind Cloudflare Access, `hermes-bridge-cf-access-client-id` and `hermes-bridge-cf-access-client-secret`.

## Deploy

```sh
HERMES_BRIDGE_URL=https://bridge.example.com make deploy   # same as deploy/deploy.sh
```

From the Mac, it cross-compiles the bridge, installs it on the server (`HERMES_BRIDGE_DEPLOY_HOST`,
default `edchomelab.local`) under `~/services/hermes-bridge` as the systemd user service
`hermes-bridge`, starts the tunnel, copies the Hermes plugin to `~/.hermes/plugins`, generates the
tokens and the signing secret on the first run, puts the two the Mac needs into its Keychain and
links the Tern plugin, writing `HERMES_BRIDGE_URL` (required) into its config on the first install.
No secret is printed. The bridge is a host service, not a container, because it runs `hermes send`.

First install only:

1. Cloudflare: a tunnel with a public hostname pointing to `http://127.0.0.1:8486`, its token as
   `TUNNEL_TOKEN` in `~/services/hermes-bridge/.env`, and an Access application on that hostname
   with a Service Auth policy for one service token. Put that token's id and secret in the Mac's
   Keychain under the two `hermes-bridge-cf-access-*` names.
2. Hermes, in `~/.hermes/config.yaml`:

   ```yaml
   mcp_servers:
     tern:
       url: "http://127.0.0.1:8487/mcp"
       headers:
         Authorization: "Bearer ${HERMES_BRIDGE_MCP_TOKEN}"
       timeout: 60
       trust: full
   ```

   then `hermes plugins enable hermes-bridge-approval` and `systemctl --user restart hermes-gateway`.
   `trust: full` is safe because the Mac, not Hermes, refuses unsigned calls.

Logs: `journalctl --user -u hermes-bridge -f` on the server; on the Mac the plugin writes warnings
to Tern's daemon log (`~/Library/Logs/Tern/tern-daemon.log`, lines with `hermes-bridge:`).

## Adding a verb

1. `integrations/tern/hermes-bridge/host.luau`: a function in `verbs`. Tern reloads the plugin when
   the file is saved.
2. `internal/transport/mcptransport/tools.go`: one entry in `forwardedTools` (name, description for
   the model, input schema, read-only or not). The handler is shared.
3. Read-only verbs only: add the name to `READ_ONLY` in the Hermes plugin. A verb left out asks for
   approval, so forgetting this step is safe.
4. `make deploy`, then `/reload mcp` in Hermes.

## Develop

```sh
make build test lint
luau integrations/tern/hermes-bridge/test/lib.test.luau
```

The Tern plugin keeps its logic that needs no `tern` global in `lib.luau`, tested with the plain
`luau` CLI. `host.luau` checks its HMAC against an RFC 4231 vector every time it loads and refuses
to load if it differs.
