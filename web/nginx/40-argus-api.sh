#!/bin/sh
# Writes /tmp/nginx/api.conf, which nginx.conf includes, before nginx starts.
#
# ARGUS_API_UPSTREAM set, for example http://api:8080: /api, /auth, /runner and /webhooks are
# proxied there. Not set: they answer 404.
#
# One template of the image cannot leave a block out, so two files exist and this script
# picks one. The target is under /tmp, the only path that is writable on a read only
# root filesystem.
set -eu

out=/tmp/nginx
mkdir -p "$out"

if [ -z "${ARGUS_API_UPSTREAM:-}" ]; then
  cp /etc/nginx/argus/api-off.conf "$out/api.conf"
  echo "$0: ARGUS_API_UPSTREAM is not set, /api, /auth, /runner and /webhooks answer 404"
  exit 0
fi

# A scheme and a host with an optional port, nothing else. The value lands in the
# configuration of nginx, so anything that could end the directive is refused.
case "$ARGUS_API_UPSTREAM" in
  # No https: the proxy would not verify the certificate of the upstream. The server sits
  # next to this container on a private network.
  http://*) host=${ARGUS_API_UPSTREAM#*://} ;;
  *) host= ;;
esac
case "$host" in
  "" | *[!]A-Za-z0-9.:_[-]*)
    echo "$0: ARGUS_API_UPSTREAM must be http://host[:port] without a path" >&2
    exit 1
    ;;
esac

# Only this one variable is replaced. The variables of nginx such as $http_host stay.
# shellcheck disable=SC2016
envsubst '${ARGUS_API_UPSTREAM}' < /etc/nginx/argus/api-proxy.conf.template > "$out/api.conf"
echo "$0: /api, /auth, /runner and /webhooks are proxied to $ARGUS_API_UPSTREAM"
