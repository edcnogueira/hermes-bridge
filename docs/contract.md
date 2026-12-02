# Wire contract

What the three programs say to each other.

```
Hermes --MCP, 127.0.0.1:8487--> bridge <--HTTPS long-poll, through the tunnel-- Tern plugin (Mac)
```

- **bridge**: queue and MCP server. It never inspects or alters what Hermes signed.
- **Tern plugin**: polls the bridge, verifies the signature, runs the verb, answers.
- **Hermes plugin**: asks the user to approve write verbs and signs every forwarded call.

The bridge holds no signing secret, so it cannot forge a call. Only Hermes and the Mac share it.

## Approval token (opaque to the bridge)

`v1.<b64url(payload)>.<b64url(HMAC-SHA256(secret, payload bytes))>`, base64url without padding.

`payload` is UTF-8 JSON: `{"v":1,"id":"<32 hex>","exp":<unix seconds>,"verb":"<tool name>","args":{...}}`.

The Mac runs `payload.verb` with `payload.args` after checking, in this order: the signature, `v`,
that `exp` is not past and not more than 10 minutes ahead, and that `id` was not used before (ids
are remembered until they expire, across plugin reloads). The plain MCP arguments are for the
bridge's bookkeeping only. Hermes mints tokens valid for 120 seconds.

## Listener 1: plugin API (`127.0.0.1:8486`, published through the tunnel)

Every route except `/healthz` requires `Authorization: Bearer <HERMES_BRIDGE_PLUGIN_TOKEN>`; `401` otherwise.

| Route | Body | Answer |
| --- | --- | --- |
| `GET /healthz` | | `200 ok` |
| `GET /v1/poll?wait=N` | | Waits up to N seconds (default 25, at most 30). `200 {"id":"<command id>","token":"<approval token>"}` or `204`. One command per answer, oldest first. `400` when `wait` is not a number. |
| `POST /v1/commands/{id}/result` | `{"ok":true,"result":<any JSON>}` or `{"ok":false,"error":"text"}` | `204`. `404` for an unknown, expired or already answered id. For a tool that starts a job, the job record is created here, before the `204`. |
| `PUT /v1/jobs/{id}/files/{name}` | raw bytes, at most 50 MiB | `204`. `404` unknown job. `400` when `name` is not a plain file name (has `/` or `\`, starts with `.`, is empty). `413` over the limit. Stored as `<files dir>/<job id>/<name>`, replacing an earlier upload of that name. |
| `POST /v1/jobs/{id}/done` | `{"status":<exit status>,"result":"text","files":["a.pdf"]}` | `204` after the notifications were sent (a few seconds each). `404` unknown job, `400` for a bad name in `files`. Marks the job `done` (status 0) or `failed`. A second `done` is `204` and does nothing. |

The Mac is online while a poll is waiting, or when the last one ended less than 45 seconds ago.

## Listener 2: MCP (`127.0.0.1:8487`, never published)

`/mcp` is streamable HTTP behind `Authorization: Bearer <HERMES_BRIDGE_MCP_TOKEN>`; `GET /healthz` is open.

### Local tools (answered by the bridge, read-only)

- `status` → `{"mac_online":bool,"mac_last_seen":"RFC3339"|null,"jobs":[{id,project,state,exit_status,started_at,finished_at}]}`, the 10 newest jobs.
- `job_get` `{id}` → `{id,project,prompt,state,exit_status,result,files:[absolute paths],pane,cwd,started_at,finished_at}`.

Job `state`: `running`, `done`, `failed`.

### Forwarded tools

One table (`forwardedTools`) and one handler. Every schema also has `approval` (string), filled in by the Hermes plugin.

| Tool | Input | Read-only | Starts a job |
| --- | --- | --- | --- |
| `sessions_list` | none | yes | no |
| `pane_read` | `pane` (id or title), `lines` (default 60, at most 400) | yes | no |
| `pane_send` | `pane` (id), `text` | no | no |
| `job_start` | `project` (named tab, or `Session/Tab`), `prompt` | no | yes |

The handler:

1. `approval` empty: tool error `missing approval token: is the hermes-bridge-approval Hermes plugin enabled?`.
2. Mac offline: tool error `Mac offline (last seen ...): nothing was sent`. Nothing is queued.
3. Queues `{id, token}` (at most 64 waiting) and waits for the result up to the command timeout (25 s).
4. Timeout: drops the command if no poll took it yet; the tool error says whether it had been delivered.
5. `ok:false`: tool error with the Mac's text.
6. `ok:true`: the Mac's `result` is the tool result, as text and, when it is a JSON object, as structured content.
7. A tool that starts a job gets `job_id` (the command id) added to its result.

A command no poll took within 120 seconds is dropped.

### What the Mac answers

- `sessions_list` → `{"sessions":[{"name","tabs":[{"name","number","panes":[{"pane","title","cwd","program","exited","working","idle_seconds","agent","last_command":{"line","status","took_ms","at"}}]}]}],"projects":["Session/Tab"]}`.
- `pane_read` → `{"pane","text","last_command"}`.
- `pane_send` → `{"pane","title","typed":true}`.
- `job_start` → `{"project":"Session/Tab","cwd","pane"}`.

## Jobs on the Mac

- Folder: `<plugin data>/jobs/<job id>/` with `prompt.md` (what omp was given).
- Command: `tern new tab <session> --cwd <project directory> --keep-open --json -- omp -p --max-cost <n> <prompt>`.
- The prompt tells omp to write its summary to `resultado.md` in that folder and to copy there every file to hand back.
- On `pane_exited`: every file in the folder except `prompt.md`, `resultado.md` and dotfiles is uploaded (25 MiB each at most), then `done` is posted with the exit status and `resultado.md` (or the end of the pane's screen when omp wrote none).
- A job stays in the plugin's `kv.json` until the bridge took it, so a dropped connection only delays it. A `404` from the bridge drops it.

## Notification

On `done` the bridge runs `<hermes bin> send --to <target> <message>`, once with the text and once per file with `[[as_document]] MEDIA:<absolute path>`:

```
✅ Tarefa concluída · <project>          (❌ Tarefa falhou (status <n>) · <project> when the status is not 0)
job <id>

<result, at most 3000 characters; "(sem resumo)" when empty>
```
