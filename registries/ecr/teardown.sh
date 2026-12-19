#!/bin/sh
set -eu
aws ecr delete-repository --repository-name "$CONFORMANCE_REPO1" --force >/dev/null 2>&1 || true
aws ecr delete-repository --repository-name "$CONFORMANCE_REPO2" --force >/dev/null 2>&1 || true
