local lib = require("../lib")

local failures = 0
local function check(name: string, got: any, want: any)
	if got ~= want then
		failures += 1
		print(string.format("FAIL %s: got %s, want %s", name, tostring(got), tostring(want)))
	end
end

local function fake_sha256(data: string): string
	local h = 5381
	for i = 1, #data do
		h = (h * 33 + string.byte(data, i)) % 4294967296
	end
	return string.rep(string.format("%08x", h), 8)
end

local function unhex(hex: string): string
	return (hex:gsub("%x%x", function(b)
		return string.char(tonumber(b, 16) :: number)
	end))
end

local SECRET = "0123456789abcdef0123456789abcdef"
local now = 1000
local deps = {
	sha256 = fake_sha256,
	b64decode = function(text: string): string
		if #text % 2 ~= 0 or text:find("%X") then
			error("bad encoding")
		end
		return unhex(text)
	end,
	json_decode = function(text: string): any
		local id, exp, verb = text:match('^{"v":1,"id":"(%w+)","exp":(%d+),"verb":"(%w+)","args":{}}$')
		if not id then
			error("bad json")
		end
		return { v = 1, id = id, exp = tonumber(exp), verb = verb, args = {} }
	end,
	now = function()
		return now
	end,
}

local function hex(text: string): string
	return (text:gsub(".", function(c)
		return string.format("%02x", string.byte(c))
	end))
end

local function token(id: string, exp: number, secret: string?): string
	local payload = string.format('{"v":1,"id":"%s","exp":%d,"verb":"ping","args":{}}', id, exp)
	return "v1." .. hex(payload) .. "." .. lib.hmac(fake_sha256, secret or SECRET, payload)
end

local seen = {}
local call, why = lib.verify(deps, SECRET, token("a1", 1100), seen)
check("valid token verb", call and call.verb, "ping")
check("valid token no reason", why, nil)

call, why = lib.verify(deps, SECRET, token("a1", 1100), seen)
check("replay refused", why, "token already used")

call, why = lib.verify(deps, SECRET, token("a2", 1100, "another secret, same length as it"), seen)
check("wrong secret refused", why, "bad signature")

local good = token("a3", 1100)
local tampered = good:gsub("^v1%.(%x+)", function(p)
	return "v1." .. p:sub(1, -3) .. hex("~")
end)
call, why = lib.verify(deps, SECRET, tampered, seen)
check("tampered payload refused", why, "bad signature")
check("tampered payload not recorded", seen.a3, nil)

call, why = lib.verify(deps, SECRET, token("a4", 999), seen)
check("expired refused", why, "expired token")

call, why = lib.verify(deps, SECRET, token("a5", 5000), seen)
check("far expiry refused", why, "token expires too far ahead")

call, why = lib.verify(deps, SECRET, "v1.zz.zz", seen)
check("undecodable refused", why, "malformed token")
call, why = lib.verify(deps, SECRET, nil, seen)
check("missing refused", why, "no token")

now = 1200
call, why = lib.verify(deps, SECRET, token("a6", 1300), seen)
check("later token accepted", call ~= nil, true)
check("expired ids pruned", seen.a1, nil)

local ls = {
	sessions = {
		{
			name = "KodaCoda",
			tabs = {
				{ name = "Geral", number = 1, blocks = { { id = 14, cwd = "/k", focused = true } } },
				{
					name = "Digitalize",
					number = 2,
					blocks = { { id = 20, cwd = "/k/other" }, { id = 21, cwd = "/k/digitalize", focused = true } },
				},
				{ number = 3, blocks = { { id = 30, cwd = "/k/unnamed", focused = true } } },
			},
		},
		{ name = "Setare", tabs = { { name = "geral", number = 1, blocks = { { id = 40, cwd = "/s", focused = true } } } } },
	},
}
check("projects count", #lib.projects(ls), 3)
local project, err = lib.find_project(ls, "digitalize")
check("project by tab name", project and project.cwd, "/k/digitalize")
check("project session", project and project.session, "KodaCoda")
project, err = lib.find_project(ls, "geral")
check("repeated name refused", project, nil)
check("repeated name lists options", err, '"geral" is a tab in several sessions; use one of: KodaCoda/Geral, Setare/geral')
project, err = lib.find_project(ls, "setare/GERAL")
check("project by session/tab", project and project.cwd, "/s")
project, err = lib.find_project(ls, "unnamed")
check("unnamed tab is not a project", project, nil)
check("unknown lists named tabs", err, 'no named tab "unnamed". Named tabs: KodaCoda/Geral, KodaCoda/Digitalize, Setare/geral')

local view = lib.sessions(ls, { panes = { { pane = 21, working = true, quiet_ms = 4500, omp_session_file = "/x.jsonl" } } }, {
	["21"] = { line = "make test", status = 2 },
})
local pane = view.sessions[1].tabs[2].panes[2]
check("pane id as text", pane.pane, "21")
check("pane working", pane.working, true)
check("pane idle seconds", pane.idle_seconds, 4)
check("pane is agent", pane.agent, true)
check("pane last command status", pane.last_command.status, 2)
check("pane without inspect info", view.sessions[1].tabs[1].panes[1].agent, nil)
check("big ids keep every digit", lib.id(4604204941314), "4604204941314")

check("tail keeps last lines", lib.tail("a\nb\nc\nd\n\n\n", 2, 100), "c\nd")
check("tail of a short text", lib.tail("only", 60, 100), "only")
check("tail caps characters", lib.tail("aaaa\nbbbb", 5, 6), "a\nbbbb")

local files = lib.deliverables({ ".DS_Store", "prompt.md", "relatório final.pdf", "resultado.md" })
check("deliverables", table.concat(files, "|"), "relatório final.pdf")
check("urlencode", lib.urlencode("relatório final.pdf"), "relat%C3%B3rio%20final.pdf")

check("job prompt never starts as a flag", lib.job_prompt("--help", "/d", "ab"):sub(1, 1), "T")

if failures > 0 then
	error(failures .. " failed")
end
print("ok lib")
