#!/usr/bin/env bash
# Starts the server image, waits for it to be healthy, checks that it serves
# the web app and refuses anonymous API calls, and that the agent image runs.
#
#   scripts/container-smoke.sh foreman:dev foreman-agent:dev
set -euo pipefail
server=${1:?server image}
agent=${2:?agent image}
name="foreman-smoke-$$"
port=${SMOKE_PORT:-18497}
cleanup() { docker rm -f "$name" >/dev/null 2>&1 || true; }
trap cleanup EXIT

docker run -d --name "$name" --read-only --cap-drop ALL --security-opt no-new-privileges:true \
  -p "127.0.0.1:${port}:8080" -e FOREMAN_BOOTSTRAP_PASSWORD=smoke-test-password-123 \
  --mount type=volume,dst=/var/lib/foreman "$server" >/dev/null

status=
for _ in $(seq 1 60); do
  status=$(docker inspect -f '{{.State.Health.Status}}' "$name")
  [[ $status == healthy ]] && break
  sleep 1
done
if [[ $status != healthy ]]; then
  echo "server is $status:" >&2
  docker logs "$name" >&2
  exit 1
fi
fail() { echo "$1" >&2; docker logs "$name" >&2; exit 1; }
code=$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:${port}/")
[[ $code == 200 ]] || fail "the web app answered $code"
code=$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:${port}/api/v1/tasks")
[[ $code == 401 ]] || fail "an anonymous API call answered $code, not 401"
docker run --rm "$server" version
docker run --rm "$agent" version
# Without a server and token the agent must refuse to start.
if docker run --rm "$agent" run >/dev/null 2>&1; then
  echo "the agent started without a server and token" >&2
  exit 1
fi
echo "container smoke test passed"
