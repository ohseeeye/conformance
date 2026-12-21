#!/bin/sh
set -eu
docker exec -u git "$CONFORMANCE_CONTAINER_ID" \
  forgejo admin user create \
  --username conformance \
  --password conformance-pass \
  --email conformance@example.com \
  --admin \
  --must-change-password=false
