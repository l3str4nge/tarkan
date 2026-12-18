#!/usr/bin/env bash
# Nightly: fresh branch -> image -> new coder template with golden snapshot.
# Usage: nightly.sh <project>   (reads projects/<project>/project.env)
set -euo pipefail
export PATH="$HOME/go/bin:/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin"

PROJECT=${1:?usage: nightly.sh <project>}
TARKAN=$HOME/projects/tarkan
PDIR=$TARKAN/projects/$PROJECT
# project.env sets: REPO_URL (https), BRANCH, GH_SECRET_NS, GH_SECRET_NAME
# shellcheck source=/dev/null
source "$PDIR/project.env"

SRC=$PDIR/src                     # git clone of the project, gitignored
TPL=$PDIR/template.yaml           # source template, never modified here
REG=localhost:5001
IMAGE=$PROJECT-agent
STAMP=$(date +%Y%m%d-%H%M)
NAME=$PROJECT-coder-$STAMP
GEN_DIR=$TARKAN/generated/$PROJECT
GEN=$GEN_DIR/$NAME.yaml
STATE=$TARKAN/state/$PROJECT
mkdir -p "$STATE" "$GEN_DIR" "$TARKAN/logs"

exec 9>"/tmp/tarkan-nightly-$PROJECT.lock"
flock -n 9 || { echo "already running"; exit 1; }

STARTED=$(date -Is)
STEP="start"
COMMIT=""
DIGEST=""
log() { echo "$(date +%T) $*"; [[ $* == [0-9]/6* ]] && STEP="$*"; true; }
ate() { kubectl ate "$@" 2> >(grep -v 'no --token-file' >&2); }

finish() {
  local rc=$? status=ok
  [[ $rc -ne 0 ]] && status=failed
  jq -n --arg status "$status" --arg step "$STEP" --argjson rc "$rc" \
        --arg started "$STARTED" --arg finished "$(date -Is)" \
        --arg template "$NAME" --arg commit "$COMMIT" --arg digest "$DIGEST" \
        '{status:$status, step:$step, rc:$rc, started:$started, finished:$finished,
          template:$template, commit:$commit, digest:$digest}' \
    > "$STATE/last-build.json.tmp" && mv "$STATE/last-build.json.tmp" "$STATE/last-build.json"
}
trap finish EXIT

log "1/6 git: fresh $BRANCH"
# The SSH key has a passphrase, so cron fetches over HTTPS with the same
# GitHub token the agents get injected. Env vars keep it out of ps and logs.
GH_BASIC=$(kubectl get secret -n "$GH_SECRET_NS" "$GH_SECRET_NAME" -o jsonpath='{.data.basic}' | base64 -d)
GIT_CONFIG_COUNT=1 \
GIT_CONFIG_KEY_0="http.https://github.com/.extraHeader" \
GIT_CONFIG_VALUE_0="Authorization: Basic $GH_BASIC" \
  git -C "$SRC" fetch -q "$REPO_URL" "$BRANCH"
unset GH_BASIC
git -C "$SRC" reset -q --hard FETCH_HEAD
git -C "$SRC" clean -qfdx
COMMIT=$(git -C "$SRC" rev-parse --short HEAD)
log "    $BRANCH @ $COMMIT"

log "2/6 build + push"
docker build -q -t "$REG/$IMAGE:$STAMP" "$PDIR" >/dev/null
# Registry digest from push output; RepoDigests[0] can be wrong.
DIGEST=$(docker push "$REG/$IMAGE:$STAMP" | awk '/digest:/{print $3}')
[[ $DIGEST == sha256:* ]] || { log "no digest"; exit 1; }
log "    $DIGEST"

log "3/6 template $NAME"
sed -E \
  -e "s/name: $PROJECT-coder-[0-9a-z-]+/name: $NAME/" \
  -e "s#$IMAGE@sha256:[0-9a-f]+#$IMAGE@$DIGEST#" \
  "$TPL" > "$GEN"
ate create actor-template -f "$GEN"
log "    $GEN"

log "4/6 waiting for golden (max 30 min)"
TAG=""
for _ in $(seq 180); do
  ST=$(ate get actor-templates -a tarkan -o json | jq -c --arg n "$NAME" \
    '.actorTemplates[] | select(.metadata.name==$n) | .status.goldenSnapshotStatus // {}')
  ERR=$(jq -r '.errorMessage // empty' <<<"$ST")
  TAG=$(jq -r '.goldenTag.name // empty' <<<"$ST")
  [[ -n $ERR ]] && { log "golden FAILED: $ERR"; exit 1; }
  [[ -n $TAG ]] && break
  sleep 10
done
[[ -n $TAG ]] || { log "golden timeout"; exit 1; }
echo "$NAME" > "$STATE/current-template"

log "5/6 delete old templates without actors"
USED=$(ate get actors -a tarkan -o json | jq -r '.actors[]?.actorTemplate.name' | sort -u)
for t in $(ate get actor-templates -a tarkan -o json \
           | jq -r '.actorTemplates[].metadata.name' | grep "^$PROJECT-coder-"); do
  [[ $t == "$NAME" ]] && continue
  if grep -qx "$t" <<<"$USED"; then log "    keep $t (in use)"; continue; fi
  ate delete actor-template "$t" -a tarkan
  rm -f "$GEN_DIR/$t.yaml"
  log "    deleted $t"
done

log "6/6 cleanup (local image tags, old logs)"
docker images "$REG/$IMAGE" --format '{{.Tag}}' | sort -r | tail -n +4 \
  | xargs -r -I{} docker rmi "$REG/$IMAGE:{}" >/dev/null
docker image prune -f >/dev/null
find "$TARKAN/logs" -name 'nightly-*.log' -mtime +14 -delete
STEP="done"
log "done: $NAME"
