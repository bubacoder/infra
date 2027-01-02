#!/bin/sh
# Acquisition agent only. LAPI owns the Central API and console identities.
set -eu
umask 077

config=/etc/crowdsec/config.yaml
credentials=/etc/crowdsec/agent-credentials/local_api_credentials.yaml

for path in "$config" /etc/crowdsec/acquis.yaml /etc/crowdsec/hub/.index.json "$credentials"; do
    [ -s "$path" ] || {
        echo "Required CrowdSec agent state is missing: $path" >&2
        exit 1
    }
done

# -no-api prevents a second LAPI in this Pod. -no-capi keeps all central
# reporting on the single LAPI writer.
exec crowdsec -c "$config" -no-api -no-capi
