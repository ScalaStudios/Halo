#!/usr/bin/env bash
set -euo pipefail

image_var="$1"
script="$2"
here=$(cd "$(dirname "$0")" && pwd)

set -a
. "$here/../versions"
set +a
image="${!image_var:?unknown image variable $image_var}"

docker version --format 'docker {{.Server.Version}}'
name="halo-ci-${SHIPYARD_JOB_ID:?}-$$"
network="$name"
cleanup() {
  docker rm -f "$name" "$name-postgres" >/dev/null 2>&1 || true
  docker network rm "$network" >/dev/null 2>&1 || true
}
trap cleanup EXIT

docker network create "$network" >/dev/null
env_args=(--env-file "$here/../versions" -e CI=true -e SHIPYARD_GIT_REF -e SHIPYARD_GIT_SHA)

if [ "${CONTAINER_POSTGRES:-}" = 1 ]; then
  docker run -d --name "$name-postgres" --network "$network" --network-alias postgres \
    -e POSTGRES_USER=halo -e POSTGRES_PASSWORD=halo -e POSTGRES_DB=halo "$POSTGRES_IMAGE" >/dev/null
  for _ in $(seq 1 60); do
    docker exec "$name-postgres" pg_isready -U halo -d halo >/dev/null 2>&1 && break
    sleep 2
  done
  docker exec "$name-postgres" pg_isready -U halo -d halo
  env_args+=(-e HALO_TEST_DATABASE_URL=postgres://halo:halo@postgres:5432/halo)
fi

tar -C "${SHIPYARD_WORKSPACE:?}" -cf - . | timeout "${CONTAINER_TIMEOUT:-30m}" docker run --rm -i --init --name "$name" \
  --network "$network" \
  "${env_args[@]}" \
  -v halo-ci-gomod:/go/pkg/mod \
  -v halo-ci-gobuild:/root/.cache/go-build \
  -v halo-ci-bun:/root/.bun/install/cache \
  -w /w --entrypoint sh "$image" -c 'mkdir -p /w && tar --no-same-owner -xf - -C /w && exec bash -euo pipefail "$1"' sh "$script"
