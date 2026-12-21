#!/bin/sh
set -eu
docker exec "$CONFORMANCE_CONTAINER_ID" \
  pulpcore-manager reset-admin-password --password conformance-pass
