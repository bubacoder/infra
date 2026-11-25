#!/bin/sh
set -eu
# /proc/net resolves through self/net, even on a bind mount of host /proc.
# Keep other proc entries intact, but point network collectors at host PID 1.
mkdir -p /run/node-exporter/proc
for entry in /host/proc/*; do
    name=${entry##*/}
    case "$name" in
        net|[0-9]*) continue ;;
    esac
    ln -sfn "$entry" "/run/node-exporter/proc/$name"
done
ln -sfn /host/proc/1/net /run/node-exporter/proc/net
test -r /run/node-exporter/proc/net/dev
exec /bin/node_exporter \
    --no-collector.netdev.netlink \
    --path.procfs=/run/node-exporter/proc \
    --path.sysfs=/host/sys \
    --path.rootfs=/host/root \
    "$@"
