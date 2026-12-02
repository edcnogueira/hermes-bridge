local lib = require("./lib")

assert(
	lib.hmac(tern.sha256, "Jefe", "what do ya want for nothing?")
		== "5bdcc146bf60754e6a042426089575c75a003f089d2739839dec58b964ec3843",
	"hermes-bridge: HMAC self-check failed"
)

local DATA = tern.plugin.data
local CONFIG = DATA .. "/config.json"
local JOBS = DATA .. "/jobs"
local MAX_FILE = 25 * 1024 * 1024
local KEYCHAIN = {
	token = "hermes-bridge-plugin-token",
	secret = "hermes-bridge-approval-secret",
	cf_id = "hermes-bridge-cf-access-client-id",
	cf_secret = "hermes-bridge-cf-access-client-secret",
}

local config: any = nil
local secrets: { [string]: string } = {}
local seen: { [string]: number } = tern.kv.get("seen") or {}
local jobs: { [string]: any } = tern.kv.get("jobs") or {}
local sending: { [string]: boolean } = {}
local last: { [string]: any } = {}

local function warn(...)
	tern.log.warn("hermes-bridge:", ...)
end

local function trim(text: string): string
	return (text:gsub("%s+$", ""))
end

local function tern_cli(args: { string }, cb: (boolean, string) -> ())
	local argv = { "tern" }
	for _, arg in args do
		table.insert(argv, arg)
	end
	local ok, err = pcall(tern.process.run, argv, { timeout_ms = 15000 }, function(r)
		if r.status == 0 then
			cb(true, r.stdout)
		else
			cb(false, trim(if r.stderr ~= "" then r.stderr else r.stdout))
		end
	end)
	if not ok then
		cb(false, tostring(err))
	end
end

local function tern_json(args: { string }, cb: (boolean, any) -> ())
	tern_cli(args, function(ok, out)
		if not ok then
			return cb(false, out)
		end
		local decoded, value = pcall(tern.json.decode, out)
		cb(decoded, if decoded then value else "tern " .. args[1] .. ": unreadable output")
	end)
end

local function api(method: string, path: string, body: string?, cb: (any) -> (), timeout_ms: number?)
	local headers = { Authorization = "Bearer " .. secrets.token, ["Content-Type"] = "application/json" }
	if secrets.cf_id and secrets.cf_secret then
		headers["CF-Access-Client-Id"] = secrets.cf_id
		headers["CF-Access-Client-Secret"] = secrets.cf_secret
	end
	tern.fetch(config.url .. path, { method = method, headers = headers, body = body, timeout_ms = timeout_ms or 30000 }, cb)
end

local function failed(r: any): string?
	if r.error then
		return r.error
	end
	return if r.status >= 300 then "bridge answered " .. r.status else nil
end

local function save_jobs()
	tern.kv.set("jobs", jobs)
end

local function deliver(key: string)
	local job = jobs[key]
	if not job or job.finished == nil or sending[key] then
		return
	end
	sending[key] = true
	local function stop(r: any)
		sending[key] = nil
		local why = failed(r)
		if why and r.status ~= 404 then
			return warn("job", job.id, "not delivered yet:", why)
		end
		if why then
			warn("job", job.id, "dropped: the bridge does not know it. Its files stay in", job.dir)
		end
		jobs[key] = nil
		save_jobs()
	end

	local function send(result: string)
		local listed, names = pcall(tern.fs.list, job.dir)
		local files = lib.deliverables(if listed then names else {})
		local sent = tern.json.array()
		local function step(i: number)
			if i > #files then
				local body = tern.json.encode({ status = job.finished, result = result, files = sent })
				return api("POST", "/v1/jobs/" .. job.id .. "/done", body, stop, 150000)
			end
			local readable, bytes = pcall(tern.fs.read, job.dir .. "/" .. files[i], MAX_FILE)
			if not readable then
				result ..= "\n\n(arquivo não enviado: " .. files[i] .. ")"
				return step(i + 1)
			end
			api("PUT", "/v1/jobs/" .. job.id .. "/files/" .. lib.urlencode(files[i]), bytes, function(r)
				if failed(r) then
					return stop(r)
				end
				table.insert(sent, files[i])
				step(i + 1)
			end, 120000)
		end
		step(1)
	end

	local wrote, summary = pcall(tern.fs.read, job.dir .. "/resultado.md", 64 * 1024)
	if wrote and trim(summary) ~= "" then
		return send(lib.tail(summary, 400, 6000))
	end
	tern_cli({ "capture", key }, function(ok, screen)
		send("(o omp não gravou resultado.md; fim da tela do painel:)\n\n" .. (if ok then lib.tail(screen, 40, 4000) else screen))
	end)
end

local function finish(key: string, status: number)
	jobs[key].finished = status
	save_jobs()
	deliver(key)
end

local function reconcile()
	if next(jobs) == nil then
		return
	end
	tern_json({ "inspect", "--json" }, function(ok, inspect)
		if not ok then
			return warn("reconcile:", inspect)
		end
		local panes = {}
		for _, p in inspect.panes do
			panes[lib.id(p.pane)] = p
		end
		for key, job in jobs do
			local p = panes[key]
			if job.finished ~= nil then
				deliver(key)
			elseif not p then
				finish(key, -1)
			elseif type(p.exited) == "number" then
				finish(key, p.exited)
			end
		end
	end)
end

local verbs: { [string]: (any, (boolean, any) -> (), string) -> () } = {}

local function pane_spec(value: any): string
	local spec = if type(value) == "number" then lib.id(value) else value
	if type(spec) ~= "string" or spec == "" or #spec > 200 or spec:sub(1, 1) == "-" then
		error("pane must be a pane id or a title", 0)
	end
	return spec
end

function verbs.sessions_list(_args, reply)
	tern_json({ "ls", "--json" }, function(ok, ls)
		if not ok then
			return reply(false, ls)
		end
		tern_json({ "inspect", "--json" }, function(ok2, inspect)
			if not ok2 then
				return reply(false, inspect)
			end
			reply(pcall(lib.sessions, ls, inspect, last))
		end)
	end)
end

function verbs.pane_read(args, reply)
	local spec = pane_spec(args.pane)
	local lines = if type(args.lines) == "number" then math.clamp(math.floor(args.lines), 1, 400) else 60
	tern_cli({ "capture", spec, "--surfaces" }, function(ok, screen)
		if not ok then
			return reply(false, screen)
		end
		reply(true, { pane = spec, text = lib.tail(screen, lines, 12000), last_command = last[spec] })
	end)
end

function verbs.pane_send(args, reply)
	local pane = tonumber(args.pane)
	if type(args.text) ~= "string" or args.text == "" then
		error("text is required", 0)
	end
	for _, p in tern.pane.list() do
		if p.pane == pane then
			tern.pane.write(p.pane, args.text .. "\r")
			return reply(true, { pane = lib.id(p.pane), title = p.title, typed = true })
		end
	end
	error("no running pane with id " .. tostring(args.pane) .. " (ids come from sessions_list)", 0)
end

function verbs.job_start(args, reply, id)
	if type(args.prompt) ~= "string" or trim(args.prompt) == "" then
		error("prompt is required", 0)
	end
	tern_json({ "ls", "--json" }, function(ok, ls)
		if not ok then
			return reply(false, ls)
		end
		local found, project, why = pcall(lib.find_project, ls, args.project)
		if not found or not project then
			return reply(false, if found then why else project)
		end
		local dir = JOBS .. "/" .. id
		local prompt = lib.job_prompt(args.prompt, dir, id)
		local prepared, problem = pcall(function()
			tern.fs.mkdir(dir)
			tern.fs.write(dir .. "/prompt.md", prompt)
		end)
		if not prepared then
			return reply(false, problem)
		end
		local cost = tostring(if type(config.max_cost_usd) == "number" then config.max_cost_usd else 5)
		local launch = { "new", "tab", project.session, "--cwd", project.cwd, "--keep-open", "--json", "--" }
		table.move({ "omp", "-p", "--max-cost", cost, prompt }, 1, 5, #launch + 1, launch)
		tern_json(launch, function(ok2, made)
			if not ok2 or type(made.block) ~= "number" then
				return reply(false, if ok2 then "tern new tab: no block in its answer" else made)
			end
			local key = lib.id(made.block)
			jobs[key] = { id = id, project = project.name, dir = dir }
			save_jobs()
			tern_cli({ "rename", key, "Hermes · " .. project.name }, function() end)
			reconcile()
			reply(true, { project = project.session .. "/" .. project.name, cwd = project.cwd, pane = key })
		end)
	end)
end

local deps = {
	sha256 = tern.sha256,
	b64decode = tern.base64.decode,
	json_decode = tern.json.decode,
	now = os.time,
}

local function handle(command: any)
	if type(command) ~= "table" or type(command.id) ~= "string" or command.id:find("%X") then
		return warn("unreadable command from the bridge")
	end
	local answered = false
	local function reply(ok: boolean, value: any)
		if answered then
			return
		end
		answered = true
		local body = if ok then { ok = true, result = value } else { ok = false, error = tostring(value) }
		api("POST", "/v1/commands/" .. command.id .. "/result", tern.json.encode(body), function(r)
			local why = failed(r)
			if why then
				warn("answer to", command.id, "not delivered:", why)
			end
		end)
	end
	local call, why = lib.verify(deps, secrets.secret, command.token, seen)
	if not call then
		return reply(false, "refused by the Mac: " .. tostring(why))
	end
	tern.kv.set("seen", seen)
	local verb = verbs[call.verb]
	if not verb then
		return reply(false, "the Mac has no verb " .. call.verb)
	end
	local ran, err = pcall(verb, call.args, reply, command.id)
	if not ran then
		reply(false, err)
	end
end

local problem: string? = nil
local delay = 0
local poll: () -> ()

local function retry(why: string)
	if why ~= problem then
		warn("bridge unreachable:", why)
		problem = why
	end
	delay = math.clamp(delay * 2, 5000, 60000)
	tern.timer(delay, poll)
end

function poll()
	api("GET", "/v1/poll?wait=25", nil, function(r)
		local why = failed(r)
		if why then
			return retry(why)
		end
		problem, delay = nil, 0
		if r.status == 200 then
			local ok, command = pcall(tern.json.decode, r.body)
			local handled, err = pcall(handle, if ok then command else nil)
			if not handled then
				warn("command failed:", tostring(err))
			end
		end
		for key in jobs do
			deliver(key)
		end
		poll()
	end, 40000)
end

tern.on("pane_exited", function(ev)
	local key = lib.id(ev.pane)
	if jobs[key] and jobs[key].finished == nil then
		finish(key, ev.status)
	end
end)

tern.on("command_finished", function(ev)
	last[lib.id(ev.pane)] = { line = ev.line, status = ev.status, took_ms = ev.took_ms, at = os.time() }
end)

local read, raw = pcall(function()
	return tern.json.decode(tern.fs.read(CONFIG, 65536))
end)
if not read or type(raw) ~= "table" or type(raw.url) ~= "string" or raw.url == "" then
	warn('not started: put {"url": "https://<bridge host>"} in ' .. CONFIG)
	return
end
config = raw
config.url = config.url:gsub("/+$", "")

local waiting = 0
for name, service in KEYCHAIN do
	waiting += 1
	tern.process.run({ "/usr/bin/security", "find-generic-password", "-s", service, "-w" }, { timeout_ms = 10000 }, function(r)
		if r.status == 0 then
			secrets[name] = trim(r.stdout)
		end
		waiting -= 1
		if waiting > 0 then
			return
		end
		if not secrets.token or not secrets.secret then
			return warn("not started: Keychain items", KEYCHAIN.token, "and", KEYCHAIN.secret, "are required")
		end
		reconcile()
		poll()
	end)
end
