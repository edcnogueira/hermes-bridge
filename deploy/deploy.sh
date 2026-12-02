#!/usr/bin/env bash
set -euo pipefail

host="${HERMES_BRIDGE_DEPLOY_HOST:-edchomelab.local}"
url="${HERMES_BRIDGE_URL:?set HERMES_BRIDGE_URL to the bridge public URL, e.g. https://bridge.example.com}"
dir="services/hermes-bridge"
here="$(cd "$(dirname "$0")" && pwd)"
root="$(cd "$here/.." && pwd)"

make -C "$root" build-linux

# shellcheck disable=SC2029
ssh "$host" "mkdir -p ~/$dir/bin ~/.config/systemd/user ~/.hermes/plugins/hermes-bridge-approval"
scp -q "$root/bin/hermes-bridge-linux-amd64" "$host:$dir/bin/hermes-bridge.new"
scp -q "$here/compose.yaml" "$host:$dir/compose.yaml"
scp -q "$here/hermes-bridge.service" "$host:.config/systemd/user/hermes-bridge.service"
rsync -rt --delete --exclude '__pycache__/' \
  "$root/integrations/hermes/hermes-bridge-approval/" "$host:.hermes/plugins/hermes-bridge-approval/"

ssh "$host" bash -s -- "$dir" <<'REMOTE'
set -euo pipefail
cd "$HOME/$1"
umask 077
touch .env
chmod 600 .env

ensure() {
  if ! grep -q "^$2=." "$1"; then
    sed -i "/^$2=/d" "$1"
    echo "$2=$(openssl rand -hex 32)" >> "$1"
    echo "[deploy] generated $2 in $1" >&2
  fi
}
ensure .env HERMES_BRIDGE_PLUGIN_TOKEN
ensure .env HERMES_BRIDGE_MCP_TOKEN

mkdir -p data
sed -i '/^HERMES_BRIDGE_\(DATA_DIR\|HERMES_BIN\)=/d' .env
cat >> .env <<EOF
HERMES_BRIDGE_DATA_DIR=$PWD/data
HERMES_BRIDGE_HERMES_BIN=$HOME/.local/bin/hermes
EOF
files="$(sed -n 's/^HERMES_BRIDGE_FILES_DIR=//p' .env | tail -n 1)"
mkdir -p "${files:-$PWD/data/files}"

hermes_env="$HOME/.hermes/.env"
if [[ -f "$hermes_env" ]]; then
  ensure "$hermes_env" HERMES_BRIDGE_APPROVAL_SECRET
  value="$(sed -n 's/^HERMES_BRIDGE_MCP_TOKEN=//p' .env)"
  if ! grep -qx "HERMES_BRIDGE_MCP_TOKEN=$value" "$hermes_env"; then
    sed -i '/^HERMES_BRIDGE_MCP_TOKEN=/d' "$hermes_env"
    echo "HERMES_BRIDGE_MCP_TOKEN=$value" >> "$hermes_env"
    echo "[deploy] wrote HERMES_BRIDGE_MCP_TOKEN to $hermes_env; restart Hermes to load it: systemctl --user restart hermes-gateway"
  fi
else
  echo "[deploy] warning: $hermes_env not found; Hermes is not set up on this host"
fi

mv bin/hermes-bridge.new bin/hermes-bridge
chmod 755 bin/hermes-bridge
if grep -q '^TUNNEL_TOKEN=.' .env; then
  docker compose up -d --remove-orphans
else
  echo "[deploy] warning: TUNNEL_TOKEN is not in $PWD/.env; the tunnel was not started"
fi
systemctl --user daemon-reload
systemctl --user enable -q hermes-bridge
systemctl --user restart hermes-bridge

sleep 2
if ! systemctl --user is-active -q hermes-bridge; then
  echo "[deploy] error: hermes-bridge is not running"
  journalctl --user -u hermes-bridge -n 30 --no-pager
  exit 1
fi
curl -fsS -m 5 -o /dev/null http://127.0.0.1:8486/healthz
curl -fsS -m 5 -o /dev/null http://127.0.0.1:8487/healthz
journalctl --user -u hermes-bridge -n 3 --no-pager
echo "[deploy] up: plugin API http://127.0.0.1:8486, MCP http://127.0.0.1:8487/mcp"
REMOTE

# shellcheck disable=SC2029
remote_value() { ssh "$host" "sed -n 's/^$2=//p' $1 | tail -n 1"; }
keep() {
  local value
  value="$(remote_value "$2" "$3")"
  [[ -n "$value" ]] || { echo "[deploy] error: $3 is empty on $host" >&2; exit 1; }
  security add-generic-password -U -a "$USER" -s "$1" -w "$value"
}
keep hermes-bridge-plugin-token "$dir/.env" HERMES_BRIDGE_PLUGIN_TOKEN
keep hermes-bridge-approval-secret .hermes/.env HERMES_BRIDGE_APPROVAL_SECRET

if command -v tern >/dev/null; then
  data="$(dirname "$(tern plugin dir)")/plugin-data/hermes-bridge"
  if [[ ! -f "$data/config.json" ]]; then
    mkdir -p "$data"
    printf '{\n  "url": "%s",\n  "max_cost_usd": 5\n}\n' "$url" > "$data/config.json"
    echo "[deploy] wrote $data/config.json"
  fi
  if tern plugin list | grep -q '^hermes-bridge '; then
    tern plugin reload hermes-bridge
  else
    tern plugin link "$root/integrations/tern/hermes-bridge"
  fi
else
  echo "[deploy] warning: tern not found; link integrations/tern/hermes-bridge by hand"
fi

echo "[deploy] done. First install only: add the MCP server to Hermes and enable the plugin (README, \"Hermes\")."
