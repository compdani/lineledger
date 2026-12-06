#!/bin/sh
# Smoke-test the candidate Juniper Tally container without live data or secrets.
#
# Usage, from the repository root:
#   deploy/pocketbase/container-smoke.sh
#
# The script builds deploy/pocketbase/Dockerfile from the repository root,
# starts the image as its non-root user, waits for the real readiness endpoint,
# checks the built SPA and persistent data path, and restarts against the same
# data directory. It never creates a superuser, runs `ops bootstrap`, or reads
# an .env file.
#
# Environment overrides:
#   DOCKER                     docker-compatible CLI (default: docker)
#   JUNIPER_TALLY_SMOKE_IMAGE  image tag (default: juniper-tally:smoke)
#   JUNIPER_TALLY_SMOKE_TMPDIR host directory for throwaway data (default: TMPDIR)
#   JUNIPER_TALLY_SMOKE_RESTART set to 0 to skip the persistence restart check

set -eu

repo_root=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
dockerfile="$repo_root/deploy/pocketbase/Dockerfile"
compose_file="$repo_root/deploy/pocketbase/compose.yaml"
docker_bin=${DOCKER:-docker}
image=${JUNIPER_TALLY_SMOKE_IMAGE:-juniper-tally:smoke}
name=${JUNIPER_TALLY_SMOKE_CONTAINER:-juniper-tally-smoke-$$}
tmp_root=${JUNIPER_TALLY_SMOKE_TMPDIR:-${TMPDIR:-/tmp}}
restart_check=${JUNIPER_TALLY_SMOKE_RESTART:-1}

fail() {
    printf 'container-smoke: %s\n' "$*" >&2
    exit 1
}

if ! command -v "$docker_bin" >/dev/null 2>&1; then
    fail "$docker_bin not found; install Docker or set DOCKER to a compatible CLI"
fi

apple_shim=0
if "$docker_bin" --help 2>&1 | grep -q 'Docker CLI subset over Apple container'; then
    apple_shim=1
fi

# Best-effort compose syntax check. The Apple container shim advertises a
# deliberately small Compose parser and can reject valid files, so a shim
# failure is reported but does not block the image smoke test. A real Docker
# Compose parse failure is fatal.
if "$docker_bin" compose -f "$compose_file" config >/dev/null 2>&1; then
    echo 'container-smoke: compose configuration parsed'
elif [ "$apple_shim" -eq 1 ]; then
    echo 'container-smoke: compose validation skipped (Apple container shim)' >&2
else
    "$docker_bin" compose -f "$compose_file" config >&2 || true
    fail 'compose configuration did not parse'
fi

tmp_dir=$(mktemp -d "$tmp_root/juniper-tally-smoke.XXXXXX")
chmod 0777 "$tmp_dir"

cleanup() {
    "$docker_bin" rm -f "$name" >/dev/null 2>&1 || true
    rm -rf "$tmp_dir"
}
trap cleanup EXIT INT TERM

"$docker_bin" rm -f "$name" >/dev/null 2>&1 || true

echo "container-smoke: building $image"
"$docker_bin" build \
    --build-arg VERSION=smoke \
    -f "$dockerfile" \
    -t "$image" \
    "$repo_root"

start_container() {
    "$docker_bin" run -d \
        --name "$name" \
        --read-only \
        --tmpfs /tmp:rw,noexec,nosuid,size=64m \
        --cap-drop ALL \
        --security-opt no-new-privileges:true \
        -v "$tmp_dir:/pb/pb_data" \
        "$image" >/dev/null
}

in_container() {
    "$docker_bin" exec "$name" "$@"
}

wait_ready() {
    i=0
    while [ "$i" -lt 60 ]; do
        if in_container wget -q -T 2 -O /dev/null \
            http://127.0.0.1:8090/api/lineledger/health/ready 2>/dev/null; then
            return 0
        fi
        i=$((i + 1))
        sleep 2
    done
    return 1
}

show_redacted_logs() {
    # A fresh PocketBase volume logs a one-time first-superuser installer URL.
    # Never copy that token into shared output when a smoke test fails.
    "$docker_bin" logs "$name" 2>&1 \
        | sed -E 's#https?://[^[:space:]]+#<redacted-url>#g' \
        | tail -20 >&2 || true
}

check_instance() {
    wait_ready || {
        echo 'container-smoke: container logs (URLs redacted):' >&2
        show_redacted_logs
        fail 'readiness endpoint did not become ready'
    }

    uid=$(in_container id -u)
    [ "$uid" = '10001' ] || fail "container is not running as uid 10001 (got $uid)"

    in_container wget -q -O /dev/null \
        http://127.0.0.1:8090/api/lineledger/health/live \
        || fail 'liveness endpoint failed'

    ready_body=$(in_container wget -q -O - \
        http://127.0.0.1:8090/api/lineledger/health/ready)
    printf '%s' "$ready_body" | grep -q '"status":"ready"' \
        || fail 'readiness response did not report ready'

    in_container wget -q -O - http://127.0.0.1:8090/ \
        | grep -q 'id="app"' \
        || fail 'SPA index was not served from the embedded build'

    in_container wget -q -O - http://127.0.0.1:8090/smoke-company/expenses/create \
        | grep -q 'id="app"' \
        || fail 'expense deep link did not serve the SPA'

    expense_api_response=$(in_container wget -S -O /dev/null \
        http://127.0.0.1:8090/api/lineledger/companies/smoke-company/expenses/options 2>&1 || true)
    printf '%s\n' "$expense_api_response" | grep -Eq 'HTTP/[0-9.]+ 401([[:space:]]|$)' \
        || fail 'expense options API did not require authentication'

    in_container wget -q -O - http://127.0.0.1:8090/api/v1/openapi.json \
        | grep -q '"openapi":' \
        || fail 'embedded OpenAPI document was not served'

    in_container wget -q -O - http://127.0.0.1:8090/juniper-tally.svg \
        | grep -q '<svg xmlns=' \
        || fail 'Juniper Tally logo was not served'

    terms=$(in_container wget -q -O - http://127.0.0.1:8090/terms.html)
    printf '%s\n' "$terms" | grep -q 'personal fork of LineLedger' \
        || fail 'public terms omitted the fork attribution'
    printf '%s\n' "$terms" | grep -q 'There are no guarantees' \
        || fail 'public terms omitted the warranty disclaimer'

    in_container sh -c 'wget -q -O - http://127.0.0.1:8090/LICENSE.txt |
        cmp - /usr/share/licenses/juniper-tally/LICENSE' \
        || fail 'public license did not match the packaged license'

    in_container grep -q 'Corresponding source:' /usr/share/doc/juniper-tally/SOURCE \
        || fail 'container did not include its corresponding source notice'

    in_container sh -c 'test -s /pb/pb_data/data.db' \
        || fail 'PocketBase data.db was not created in the persistent path'

    if [ -f "$tmp_dir/persistence-probe" ]; then
        in_container sh -c 'test -f /pb/pb_data/persistence-probe' \
            || fail 'data directory was not preserved across restart'
    fi

    if in_container sh -c 'touch /pb/.container-smoke-write 2>/dev/null'; then
        fail 'container root filesystem is writable'
    fi

    if in_container sh -c 'command -v php >/dev/null 2>&1 || command -v mysqld >/dev/null 2>&1'; then
        fail 'runtime unexpectedly contains PHP or MySQL'
    fi
}

start_container
check_instance
echo 'container-smoke: first boot passed (non-root, readiness, SPA, OpenAPI, read-only root, fork notice, no PHP/MySQL)'

if [ "$restart_check" != '0' ]; then
    printf 'container-smoke persistence probe\n' > "$tmp_dir/persistence-probe"
    "$docker_bin" rm -f "$name" >/dev/null
    start_container
    check_instance
    echo 'container-smoke: restart against the same data directory passed'
fi

echo "container-smoke: ok ($image)"
