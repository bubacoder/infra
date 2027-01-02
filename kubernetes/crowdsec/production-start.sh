#!/bin/sh
# Production LAPI only. State is seeded by the reviewed migration operation.
set -eu
umask 077

config=/etc/crowdsec/config.yaml
required="
/etc/crowdsec/config.yaml
/etc/crowdsec/profiles.yaml
/data/local_api_credentials.yaml
/data/crowdsec.db
"

for path in $required; do
    [ -s "$path" ] || {
        echo "Required CrowdSec LAPI state is missing: $path" >&2
        exit 1
    }
done

if [ "${CROWDSEC_ONLINE_API:-false}" = true ]; then
    [ -s /data/online_api_credentials.yaml ] || {
        echo "CAPI credentials are missing; refusing a new registration" >&2
        exit 1
    }
fi
if [ "${CROWDSEC_CONSOLE:-false}" = true ]; then
    [ -s /data/console.yaml ] || {
        echo "Console state is missing; refusing to change enrollment" >&2
        exit 1
    }
fi

exec crowdsec -c "$config" -no-cs
