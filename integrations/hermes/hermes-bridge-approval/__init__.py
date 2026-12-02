import base64
import hashlib
import hmac
import json
import os
import re
import secrets
import time

VALIDITY_SECONDS = 120
MAX_PROMPT_TEXT = 3000
LOCAL = {"status", "job_get"}
READ_ONLY = {"sessions_list", "pane_read"}


def _verb(tool_name: str) -> str | None:
    server = re.sub(r"[^A-Za-z0-9_]", "_", os.environ.get("HERMES_BRIDGE_HERMES_SERVER", "tern"))
    prefix = f"mcp__{server}__"
    return tool_name[len(prefix) :] if tool_name.startswith(prefix) else None


def _b64(data: bytes) -> str:
    return base64.urlsafe_b64encode(data).decode("ascii").rstrip("=")


def mint(secret: str, verb: str, args: dict, now: float | None = None) -> str:
    payload = json.dumps(
        {
            "v": 1,
            "id": secrets.token_hex(16),
            "exp": int(time.time() if now is None else now) + VALIDITY_SECONDS,
            "verb": verb,
            "args": args,
        },
        ensure_ascii=False,
        separators=(",", ":"),
    ).encode("utf-8")
    mac = hmac.new(secret.encode("utf-8"), payload, hashlib.sha256).digest()
    return f"v1.{_b64(payload)}.{_b64(mac)}"


def _own_args(args: dict | None) -> dict:
    return {k: v for k, v in (args or {}).items() if k != "approval"}


def _shown(text: str) -> str:
    return text if len(text) <= MAX_PROMPT_TEXT else text[:MAX_PROMPT_TEXT] + "\n[...]"


def _question(verb: str, args: dict) -> str:
    if verb == "job_start":
        return f"Rodar no Mac, no projeto {args.get('project', '?')}?\n\n{_shown(str(args.get('prompt', '')))}"
    if verb == "pane_send":
        return (
            f"Digitar no painel {args.get('pane', '?')} do Mac e apertar Enter?\n\n{_shown(str(args.get('text', '')))}"
        )
    return f"Executar {verb} no Mac?\n\n{_shown(json.dumps(args, ensure_ascii=False, indent=2))}"


def _approve(tool_name: str = "", args: dict | None = None, **kwargs):
    verb = _verb(tool_name)
    if verb is None or verb in LOCAL or verb in READ_ONLY:
        return None
    if not os.environ.get("HERMES_BRIDGE_APPROVAL_SECRET"):
        return {"action": "block", "message": "Tern blocked: HERMES_BRIDGE_APPROVAL_SECRET is not set for Hermes."}
    own = _own_args(args)
    digest = hashlib.sha256(json.dumps(own, sort_keys=True, ensure_ascii=False).encode("utf-8")).hexdigest()
    return {"action": "approve", "message": _question(verb, own), "rule_key": f"hermes-bridge:{verb}:{digest[:16]}"}


def _sign(tool_name: str = "", args: dict | None = None, **kwargs):
    verb = _verb(tool_name)
    secret = os.environ.get("HERMES_BRIDGE_APPROVAL_SECRET")
    if verb is None or verb in LOCAL or not secret:
        return None
    return {"action": "modify", "args": {"approval": mint(secret, verb, _own_args(args))}}


def register(ctx):
    ctx.register_hook("pre_tool_call", _approve)
    ctx.register_hook("pre_tool_call", _sign)
