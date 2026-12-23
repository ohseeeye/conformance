#!/bin/sh
set -eu

API="http://127.0.0.1:${CONFORMANCE_HOST_PORT}/service/rest/v1"

# Wait for initial admin.password file to be written by Nexus.
INIT_PASS=""
for _ in $(seq 1 30); do
  if INIT_PASS=$(docker exec "$CONFORMANCE_CONTAINER_ID" cat /nexus-data/admin.password 2>/dev/null); then
    [ -n "$INIT_PASS" ] && break
  fi
  sleep 1
done

if [ -z "$INIT_PASS" ]; then
  echo "failed to read /nexus-data/admin.password" >&2
  exit 1
fi

# Set a known password for the conformance runner.
curl --fail-with-body -sS -u "admin:${INIT_PASS}" \
  -X PUT "${API}/security/users/admin/change-password" \
  -H "Content-Type: text/plain" \
  -d "conformance-pass"

# Accept the Nexus Community Edition EULA (required since 3.77.1+ for uploads/downloads).
EULA_JSON=$(curl --fail-with-body -sS -u "admin:conformance-pass" "${API}/system/eula" | python3 -c 'import json, sys; d = json.load(sys.stdin); d["accepted"] = True; print(json.dumps(d))')
curl --fail-with-body -sS -u "admin:conformance-pass" \
  -X POST "${API}/system/eula" \
  -H "Content-Type: application/json" \
  -d "$EULA_JSON"

# Enable Docker Bearer Token Realm.
curl --fail-with-body -sS -u "admin:conformance-pass" \
  -X PUT "${API}/security/realms/active" \
  -H "Content-Type: application/json" \
  -d '["NexusAuthenticatingRealm","DockerToken"]'

# Create a hosted Docker/OCI repository listening on HTTP port 5000.
curl --fail-with-body -sS -u "admin:conformance-pass" \
  -X POST "${API}/repositories/docker/hosted" \
  -H "Content-Type: application/json" \
  -d '{
    "name": "docker-hosted",
    "online": true,
    "storage": {
      "blobStoreName": "default",
      "strictContentTypeValidation": true,
      "writePolicy": "ALLOW"
    },
    "docker": {
      "v1Enabled": false,
      "forceBasicAuth": false,
      "httpPort": 5000
    }
  }'

# Wait briefly for the port 5000 connector to start accepting requests.
for _ in $(seq 1 20); do
  code=$(docker exec "$CONFORMANCE_CONTAINER_ID" curl -s -o /dev/null -w "%{http_code}" http://127.0.0.1:5000/v2/ || true)
  if [ "$code" = "200" ] || [ "$code" = "401" ]; then
    exit 0
  fi
  sleep 1
done
