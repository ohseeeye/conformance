#!/bin/sh
set -eu
aws ecr create-repository --repository-name "$CONFORMANCE_REPO1" >/dev/null
aws ecr create-repository --repository-name "$CONFORMANCE_REPO2" >/dev/null
