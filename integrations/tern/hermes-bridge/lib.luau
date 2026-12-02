local lib = {}

local function unhex(hex: string): string
	return (hex:gsub("%x%x", function(byte)
		return string.char(tonumber(byte, 16) :: number)
	end))
end

local function tohex(bytes: string): string
	return (bytes:gsub(".", function(char)
		return string.format("%02x", string.byte(char))
	end))
end

local function pad(key: string, with: number): string
	local out = table.create(64)
	for i = 1, 64 do
		out[i] = string.char(bit32.bxor(string.byte(key, i) or 0, with))
	end
	return table.concat(out)
end

function lib.hmac(sha256: (string) -> string, key: string, message: string): string
	if #key > 64 then
		key = unhex(sha256(key))
	end
	return sha256(pad(key, 0x5c) .. unhex(sha256(pad(key, 0x36) .. message)))
end

local function same(a: string, b: string): boolean
	if #a ~= #b then
		return false
	end
	local diff = 0
	for i = 1, #a do
		diff = bit32.bor(diff, bit32.bxor(string.byte(a, i), string.byte(b, i)))
	end
	return diff == 0
end

export type Deps = {
	sha256: (string) -> string,
	b64decode: (string) -> string,
	json_decode: (string) -> any,
	now: () -> number,
}

function lib.verify(deps: Deps, secret: string, token: any, seen: { [string]: number }): (any, string?)
	if type(token) ~= "string" then
		return nil, "no token"
	end
	local p64, m64 = token:match("^v1%.([%w_-]+)%.([%w_-]+)$")
	if not p64 then
		return nil, "malformed token"
	end
	local decoded, payload, mac = pcall(function()
		return deps.b64decode(p64), deps.b64decode(m64)
	end)
	if not decoded then
		return nil, "malformed token"
	end
	if not same(lib.hmac(deps.sha256, secret, payload), tohex(mac)) then
		return nil, "bad signature"
	end
	local ok, call = pcall(deps.json_decode, payload)
	if
		not ok
		or type(call) ~= "table"
		or call.v ~= 1
		or type(call.id) ~= "string"
		or type(call.exp) ~= "number"
		or type(call.verb) ~= "string"
		or type(call.args) ~= "table"
	then
		return nil, "malformed payload"
	end
	local now = deps.now()
	if call.exp < now then
		return nil, "expired token"
	end
	if call.exp > now + 600 then
		return nil, "token expires too far ahead"
	end
	for id, exp in seen do
		if exp < now then
			seen[id] = nil
		end
	end
	if seen[call.id] then
		return nil, "token already used"
	end
	seen[call.id] = call.exp
	return call, nil
end

function lib.id(n: number): string
	return string.format("%.0f", n)
end

export type Project = { name: string, session: string, cwd: string }

function lib.projects(ls: any): { Project }
	local out = {}
	for _, session in ls.sessions do
		for _, tab in session.tabs do
			if type(tab.name) == "string" and tab.name ~= "" then
				local block = tab.blocks[1]
				for _, b in tab.blocks do
					if b.focused then
						block = b
					end
				end
				if block and type(block.cwd) == "string" and block.cwd ~= "" then
					table.insert(out, { name = tab.name, session = session.name, cwd = block.cwd })
				end
			end
		end
	end
	return out
end

local function label(p: Project): string
	return p.session .. "/" .. p.name
end

function lib.find_project(ls: any, name: any): (Project?, string?)
	local all = lib.projects(ls)
	local labels = {}
	for _, p in all do
		table.insert(labels, label(p))
	end
	local known = "Named tabs: " .. table.concat(labels, ", ")
	if type(name) ~= "string" or name == "" then
		return nil, "project is required. " .. known
	end
	local want = name:lower()
	local matches = {}
	for _, p in all do
		if label(p):lower() == want then
			return p, nil
		end
		if p.name:lower() == want then
			table.insert(matches, p)
		end
	end
	if #matches == 1 then
		return matches[1], nil
	end
	if #matches == 0 then
		return nil, string.format("no named tab %q. %s", name, known)
	end
	local options = {}
	for _, p in matches do
		table.insert(options, label(p))
	end
	return nil, string.format("%q is a tab in several sessions; use one of: %s", name, table.concat(options, ", "))
end

function lib.sessions(ls: any, inspect: any, last: { [string]: any }): any
	local info = {}
	for _, p in inspect.panes do
		info[lib.id(p.pane)] = p
	end
	local sessions = {}
	for _, session in ls.sessions do
		local tabs = {}
		for _, tab in session.tabs do
			local panes = {}
			for _, b in tab.blocks do
				local id = lib.id(b.id)
				local p = info[id] or {}
				table.insert(panes, {
					pane = id,
					title = b.title,
					cwd = b.cwd,
					program = b.command or b.program,
					exited = b.exited,
					working = p.working,
					idle_seconds = if type(p.quiet_ms) == "number" then math.floor(p.quiet_ms / 1000) else nil,
					agent = p.omp_session_file ~= nil or nil,
					last_command = last[id],
				})
			end
			table.insert(tabs, { name = tab.name, number = tab.number, panes = panes })
		end
		table.insert(sessions, { name = session.name, tabs = tabs })
	end
	local projects = {}
	for _, p in lib.projects(ls) do
		table.insert(projects, label(p))
	end
	return { sessions = sessions, projects = projects }
end

function lib.tail(text: string, lines: number, max_chars: number): string
	local all = string.split((text:gsub("%s+$", "")), "\n")
	local out = table.concat(all, "\n", math.max(1, #all - lines + 1))
	return if #out > max_chars then out:sub(-max_chars) else out
end

function lib.deliverables(names: { string }): { string }
	local out = {}
	for _, name in names do
		if name ~= "prompt.md" and name ~= "resultado.md" and name:sub(1, 1) ~= "." then
			table.insert(out, name)
		end
	end
	return out
end

function lib.urlencode(text: string): string
	return (text:gsub("[^%w%._~-]", function(char)
		return string.format("%%%02X", string.byte(char))
	end))
end

function lib.job_prompt(request: string, dir: string, id: string): string
	return table.concat({
		"Tarefa enviada pelo Hermes (job " .. id .. "):",
		"",
		request,
		"",
		"---",
		"Você está rodando sem ninguém no teclado: não faça perguntas, decida e siga.",
		"Commits assinados não funcionam aqui (exigem toque na chave): não faça commit nem push.",
		"Ao terminar:",
		"1. Escreva em " .. dir .. "/resultado.md um resumo curto do que foi feito e do resultado. É o que volta para quem pediu.",
		"2. Copie para " .. dir .. "/ todo arquivo que deva ser entregue (por exemplo um PDF gerado).",
	}, "\n")
end

return lib
