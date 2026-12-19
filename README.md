# ohseeeye/conformance

Automated OCI Distribution Spec conformance test harness and static results site (`conformance.ohseeeye.com`).

## How it works

1. **Declarative targets** live under `registries/<id>/registry.yaml` (split into `self-hosted` and `managed` tiers).
2. **`cmd/runner`** builds a pinned copy of the official [`opencontainers/distribution-spec`](https://github.com/opencontainers/distribution-spec) conformance runner, starts the target registry (or connects to a managed registry with optional `setup_script`/`teardown_script`), runs the suite, and normalizes `results.yaml` + `junit.xml` into `results/<id>/latest.json` alongside the raw `report.html` and `results.yaml`.
3. **`cmd/sitegen`** reads all `results/*/latest.json` files and emits a zero-framework static HTML site:
   - **Summary (`/`)**: grouped tables for Self-Hosted and Hosted/Commercial registries.
   - **Detail (`/registries/<id>/`)**: API & Data capability grids, configuration/reproduce details, filterable test breakdown with failure traces, and links to raw reports.
4. **GitHub Actions** runs self-hosted targets on a weekly schedule, commits normalized results to an orphan `results` branch, and publishes the generated site to GitHub Pages.

## Local usage

Requires Go 1.25+ and Docker.

```sh
# List configured registries
go run ./cmd/runner list

# Validate all registry.yaml files
go run ./cmd/runner validate

# Run conformance against a self-hosted registry
go run ./cmd/runner run --out results cairn-sqlite
go run ./cmd/runner run --out results zot

# Generate the static site locally
go run ./cmd/sitegen --results results --out site --cname ""
```

## Adding a new registry

Create `registries/<id>/registry.yaml` where `id` matches the directory name:

```yaml
id: my-registry
name: My Registry
homepage: https://example.com
tier: self-hosted
version: v1.0.0

target:
  image: ghcr.io/example/my-registry:v1.0.0
  port: 5000
  healthcheck: /v2/
```

Run `go run ./cmd/runner validate` and `go run ./cmd/runner run my-registry` to verify.
