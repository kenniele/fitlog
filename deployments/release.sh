#!/usr/bin/env bash
set -euo pipefail
umask 077

root=$(cd "${1:?usage: release.sh ROOT APP_IMAGE WEB_IMAGE or ROOT --rollback}" && pwd -P)
deploy="$root/deploy"
test -f "$root/.env"
exec 9>"$root/.deploy.lock"
flock -w 120 9
[[ ! -L "$deploy" && ! -L "$deploy/releases" ]] || exit 1
export FITLOG_IMAGE FITLOG_WEB_IMAGE FITLOG_ENV_FILE="$root/.env"
base=(docker compose --project-name fitlog --project-directory "$root" --env-file "$root/.env")

# Resolve only local release directories. Never source or execute a stored script.
release_path() {
  local dir
  [[ -L "$deploy/$1" ]] || return 1
  dir=$(readlink -f "$deploy/$1") || return 1
  [[ "${dir%/*}" == "$deploy/releases" && "${dir##*/}" =~ ^[a-f0-9]{40}$ && -d "$dir" ]] || return 1
  printf '%s\n' "$dir"
}

load_pair() {
  local dir=$1 file
  for file in app.digest web.digest compose.prod.yml; do
    [[ -f "$dir/$file" && ! -L "$dir/$file" ]] || return 1
  done
  FITLOG_IMAGE=$(cat "$dir/app.digest") || return 1
  FITLOG_WEB_IMAGE=$(cat "$dir/web.digest") || return 1
  [[ "$FITLOG_IMAGE" =~ ^ghcr\.io/kenniele/fitlog@sha256:[a-f0-9]{64}$ ]] || return 1
  [[ "$FITLOG_WEB_IMAGE" =~ ^ghcr\.io/kenniele/fitlog-web@sha256:[a-f0-9]{64}$ ]] || return 1
  docker image inspect "$FITLOG_IMAGE" >/dev/null || return 1
  docker image inspect "$FITLOG_WEB_IMAGE" >/dev/null || return 1
}

resolve_image() {
  local ref=$1 digest
  docker pull "$ref" >/dev/null || return 1
  # The same image can have multiple manifests, including multiple digests in one repository.
  if [[ "$ref" == *@* ]]; then
    printf '%s\n' "$ref"
    return
  fi
  digest=$(docker image inspect "$ref" --format '{{range .RepoDigests}}{{println .}}{{end}}' |
    awk -v prefix="${ref%:*}@sha256:" 'index($0,prefix)==1 && !seen++ {print}') || return 1
  [[ "$digest" =~ @sha256:[a-f0-9]{64}$ ]] || return 1
  printf '%s\n' "$digest"
}

# Check the rendered digest pair before touching containers. Keep secrets out of logs.
configure() {
  local metadata
  compose=("${base[@]}" -f "$1/compose.prod.yml")
  metadata=$("${compose[@]}" config --format json | python3 -c '
import json, os, sys, urllib.parse
services = json.load(sys.stdin)["services"]
app = services["app"]
if app["image"] != os.environ["FITLOG_IMAGE"] or services["web"]["image"] != os.environ["FITLOG_WEB_IMAGE"]:
    sys.exit("Unexpected Compose images")
url = app["environment"]["PUBLIC_BASE_URL"]
host = urllib.parse.urlsplit(url)
if host.scheme != "https" or not host.hostname or host.username or any(c.isspace() for c in url):
    sys.exit("Invalid PUBLIC_BASE_URL")
print(app["ports"][0]["published"], url, host.hostname)
') || return 1
  read -r host_port public_url host <<< "$metadata"
}

activate() {
  local status
  "${compose[@]}" up -d --no-deps --no-build --pull never --wait --wait-timeout 120 app web || return 1
  curl -fsS --retry 10 --retry-connrefused --retry-delay 2 --max-time 10 "http://127.0.0.1:$host_port/healthz" >/dev/null || return 1
  # Resolve to this host's proxy: public DNS alone could still hit the old VPS.
  local -a proxy=(curl --resolve "$host:443:127.0.0.1" --max-time 15)
  "${proxy[@]}" -fsS "$public_url/healthz" >/dev/null || return 1
  # Older rollback bundles have no web healthcheck. Caddy can return 502
  # until Next.js starts listening even when the API is already healthy.
  "${proxy[@]}" -fsS --retry 10 --retry-delay 2 --retry-max-time 35 "$public_url/" >/dev/null || return 1
  "${proxy[@]}" -fsS "$public_url/dashboard/login" >/dev/null || return 1
  "${proxy[@]}" -fsS "$public_url/.well-known/oauth-authorization-server" |
    python3 -c 'import json,sys;sys.exit(json.load(sys.stdin)["issuer"] != sys.argv[1])' "$public_url" || return 1
  status=$("${proxy[@]}" -sS -o /dev/null -w '%{http_code}' "$public_url/mcp") || return 1
  [[ "$status" == 401 ]] || return 1
  curl -fsS --max-time 15 "$public_url/healthz" >/dev/null || return 1
}

current=
if [[ -L "$deploy/current" ]]; then
  current=$(release_path current)
  # A failed switch must be reversible without the registry.
  load_pair "$current"
  configure "$current"
elif [[ -e "$deploy/current" ]]; then
  exit 1
fi

if [[ $# == 2 && $2 == --rollback ]]; then
  [[ -n "$current" ]] || exit 1
  release=$(release_path previous)
  [[ "$release" != "$current" ]] || exit 1
  load_pair "$release"
  configure "$release"
else
  [[ $# == 3 ]] || exit 1
  release=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)
  [[ "${release%/*}" == "$deploy/releases" && "${release##*/}" =~ ^[a-f0-9]{40}$ ]] || exit 1
  [[ -f "$release/compose.prod.yml" && ! -L "$release/compose.prod.yml" ]] || exit 1
  if [[ $2 =~ ^ghcr\.io/kenniele/fitlog:[a-f0-9]{40}$ && $3 =~ ^ghcr\.io/kenniele/fitlog-web:[a-f0-9]{40}$ ]]; then
    [[ "${2##*:}" == "${3##*:}" && "${2##*:}" == "${release##*/}" ]] || exit 1
  else
    [[ $2 =~ ^ghcr\.io/kenniele/fitlog@sha256:[a-f0-9]{64}$ ]] || exit 1
    [[ $3 =~ ^ghcr\.io/kenniele/fitlog-web@sha256:[a-f0-9]{64}$ ]] || exit 1
  fi
  FITLOG_IMAGE=$(resolve_image "$2")
  FITLOG_WEB_IMAGE=$(resolve_image "$3")
  [[ ! -L "$release/app.digest" && ! -L "$release/web.digest" ]] || exit 1
  if [[ -e "$release/app.digest" || -e "$release/web.digest" ]]; then
    [[ $(cat "$release/app.digest") == "$FITLOG_IMAGE" && $(cat "$release/web.digest") == "$FITLOG_WEB_IMAGE" ]] || exit 1
  else
    printf '%s\n' "$FITLOG_IMAGE" > "$release/app.digest"
    printf '%s\n' "$FITLOG_WEB_IMAGE" > "$release/web.digest"
  fi
  configure "$release"
  "${compose[@]}" up -d --wait --wait-timeout 90 postgres
  mkdir -p "$root/backups"
  "${compose[@]}" exec -T postgres pg_dump -U fitlog -d fitlog -Fc --no-owner > "$root/backups/pre-release-$(date -u +%Y%m%dT%H%M%SZ).dump"
  "${compose[@]}" run --rm --no-deps -T app migrate </dev/null
fi

restore() {
  local status=$?
  trap - EXIT
  trap '' HUP INT TERM
  if [[ -n "$current" ]] && load_pair "$current" && configure "$current" && activate; then
    echo 'FitLog switch failed. Original images restored and verified. Database schema unchanged by recovery.' >&2
  else
    echo 'FitLog recovery unavailable or failed. Check application and database manually.' >&2
  fi
  exit "$status"
}
trap restore EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
activate

# Keep the release pointers unchanged until the HTTPS checks succeed.
trap '' HUP INT TERM
python3 - "$deploy" "$current" "$release" <<'PY'
import os, sys, tempfile
from pathlib import Path

directory, current, release = sys.argv[1:]
if current != release:
    previous = Path(directory) / "previous"
    old = os.readlink(previous) if previous.is_symlink() else None
    with tempfile.TemporaryDirectory(dir=directory) as staging:
        target = Path(staging) / "current"
        target.symlink_to(release)
        if current:
            staged = Path(staging) / "previous"
            staged.symlink_to(current)
            staged.replace(previous)
        try:
            target.replace(Path(directory) / "current")
        except OSError:
            if current:
                if old is None:
                    previous.unlink()
                else:
                    staged.symlink_to(old)
                    staged.replace(previous)
            raise
PY
trap - EXIT
echo "FitLog release ready: $FITLOG_IMAGE $FITLOG_WEB_IMAGE"
