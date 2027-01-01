#!/bin/bash
# Run before any image initialization, including on an in-place container restart.
set -euo pipefail

refuse() {
    echo "PostgreSQL storage check failed: $1" >&2
    exit 1
}

root=/var/lib/postgresql
[[ ${PGDATA:-} == "$root/${PG_MAJOR:?}/docker" ]] || refuse "unexpected data path"
[[ $# == 1 && $1 == postgres ]] || refuse "unexpected command"
# Cooperating local writers must use this same parent, including during init.
exec 9<"$root"
flock -n 9 || refuse "storage lock unavailable"
expected=${POSTGRES_SYSTEM_IDENTIFIER:-}
case ${POSTGRES_COMPOSE_MODE:-} in
    initialize)
        [[ -z $expected ]] || refuse "cannot initialize a pinned cluster"
        # A failed directory listing must not look like an empty destination.
        first=$(find "$root" -mindepth 1 -maxdepth 1 -print -quit) || refuse "cannot inspect destination"
        [[ -z $first ]] || refuse "initialization requires an empty parent"
        exec docker-entrypoint.sh "$@"
        ;;
    existing) ;; # Compatibility for existing Compose installations.
    '')
        [[ -n $expected ]] || refuse "missing system identifier"
        [[ ${POSTGRES_HOST_DATA:-} == /run/infra-postgresql/data ]] || refuse "unverified host storage path"
        ;;
    *) refuse "invalid storage mode" ;;
esac

[[ $(realpath -e "$PGDATA") == "$PGDATA" ]] || refuse "missing or redirected data directory"
case $(stat -c '%u:%g:%a' "$PGDATA") in
    # The pinned image creates 999:0 with group access disabled on fresh init.
    999:0:700|999:999:700|999:999:750) ;;
    *) refuse "unexpected data directory owner or permissions" ;;
esac
for file in PG_VERSION global/pg_control; do
    path=$PGDATA/$file
    [[ -f $path && -s $path && $(realpath -e "$path") == "$path" ]] || refuse "missing or redirected cluster metadata"
done
[[ $(<"$PGDATA/PG_VERSION") == "$PG_MAJOR" ]] || refuse "wrong major version"
control=$(LC_ALL=C gosu postgres pg_controldata "$PGDATA" 2>&1) || refuse "unreadable control data"
[[ ${control,,} != *warning* ]] || refuse "control data warning"
actual=$(awk '/^Database system identifier:/ {print $NF}' <<< "$control")
[[ $actual =~ ^[1-9][0-9]+$ ]] || refuse "invalid system identifier"
[[ -z $expected || $expected == "$actual" ]] || refuse "wrong cluster"

# Existing clusters never enter the image's mkdir/chown/initdb path.
exec gosu postgres "$@"
