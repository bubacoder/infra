#!/bin/sh
set -eu

SITE_DOMAIN="docs.${MYDOMAIN:-lab.internal}"
case "${1:-}" in
  collect)
    TAG="local/${SITE_DOMAIN}:collect"
    docker build -f docs/web/Dockerfile -t "$TAG" --target collect --progress=plain --no-cache .
    mkdir -p docs/web/public
    docker run --rm -v ./docs/web/public:/public "$TAG" cp -r /src/content /public
    ;;
  build)
    TAG="local/${SITE_DOMAIN}:latest"
    docker build -f docs/web/Dockerfile -t "$TAG" --build-arg "HUGO_BASEURL=https://${SITE_DOMAIN}" .
    ;;
  export)
    TAG="local/${SITE_DOMAIN}:latest"
    mkdir -p docs/web/public
    docker run --user "$(id -u):$(id -g)" --rm -v ./docs/web/public:/public "$TAG" cp -r /site /public
    ;;
  *)
    echo "Expected collect, build or export" >&2
    exit 2
    ;;
esac
