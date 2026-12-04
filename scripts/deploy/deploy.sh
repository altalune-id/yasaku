#!/usr/bin/env bash
# Points a running service at a new image: DEPLOY_TARGET=<railway|ecs> deploy.sh <service> <image:tag>
set -euo pipefail

target=${DEPLOY_TARGET:?DEPLOY_TARGET (railway or ecs) is not set}
case "$target" in
  railway | ecs) exec bash "$(dirname "$0")/$target.sh" "$@" ;;
  *)
    echo "deploy: unknown DEPLOY_TARGET $target (railway or ecs)" >&2
    exit 1
    ;;
esac
