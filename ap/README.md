# ap

`ap` is a development automation tool for gke-labs projects. It handles tasks like testing, building, deploying, formatting, and generating code.

## Configuration

`ap` is configured via files in the `.ap/` directory. By default, it looks for this directory in the current directory and walks up the tree until it finds one.

### Repository Root and Subtrees

The repository root (the directory containing `.git`) is the only root. Configuration is read from `<repo>/.ap/`.

Commands operate on a subtree of the repository: either the positional target where one is provided (e.g. `ap e2e autodeploy`, `ap deploy <dir>`), the subtree of the current working directory, or the whole repository when run from the root. For `ap build`, positional targets can also be image directories (`<parent>/images/<name>`); see `build` below.

### Subtree Configuration Overrides

A `.ap/` directory in a subtree can override configuration options for files beneath it. The effective configuration for a path is the base configuration at `<repo>/.ap/` with keys overridden by the nearest enclosing subtree `.ap/go.yaml`, walking up to the root. Only keys present in a subtree file override; absent keys inherit, and lists such as `skip` replace rather than merge. An explicitly written key always wins (for example, `mode: ""` or `toolchain: ""` in a subtree file overrides rather than being treated as unset), and mapping sections (such as `gofmt:`) merge per key instead of replacing the whole section. Overrides apply to per-module and per-directory settings (`gofmt`, `govet`, `govulncheck`, `tidy`, `skip`, `lint` analyzer modes and baselines, and `toolchain`), while tool version files (`proto.yaml`, `docker.yaml`, `buildctl.yaml`, `govulncheck.yaml`, `helm.yaml`, `kind.yaml`, `kubectl.yaml`, `kustomize.yaml`) and `.ap/ap.yaml` remain root-only. A subtree `.ap/` directory does not change discovery, build context, image naming, or generated presubmits. For example, to disable `govulncheck` in a subtree, create a `.ap/go.yaml` in that subtree:
```yaml
govulncheck:
  enabled: false
```

### Environment Variables

You can configure `ap` behavior by setting the following environment variables:
- `AP_CACHE_DIR`: Explicitly sets the root cache directory (defaults to `~/.cache/ap` or the OS equivalent; holds tools/protoc, plugins, and codestyle analysis cache).

## Generation

The `ap generate` command runs all generation tasks across the selected subtree in order:
1. Executable generator scripts located at `dev/tasks/generate-*` (excluding `generate-github-actions*`).
2. `go generate ./...` in modules containing `//go:generate` directives.
3. Container plugin generate tasks.
4. Built-in generators for presubmit scripts (`ap-verify-generate`, optional `ap-audit-generated`, `ap-test`, `ap-lint`, `ap-build`, `ap-e2e`) and the unified GitHub Actions workflow at `.github/workflows/ci-presubmits.yaml`.
5. Code formatting and file header stamping across sources (`ap format`: file headers, `gofmt`, `go mod tidy`, and `dev/tasks/format-*`).

### Task Scripts

`ap` discovers executable scripts under `dev/tasks/` by prefix:
- `generate-*` (excluding `generate-github-actions*`): runs first in `ap generate`, before `go generate ./...`, plugin generators, built-in generators, and `ap format`.
- `format-*`: runs in `ap format` (and at the end of `ap generate`) after built-in codestyle checks.
- `test-*` (excluding `test-e2e*`), `test-e2e*`, and `lint-*`: run before built-in and plugin tasks in `ap test`, `ap e2e`, and `ap lint`.
- `build-*`: runs after `images/*/Dockerfile` builds in `ap build`.

Before executing any discovered task script, `ap` copies `ap` and creates busybox symlinks for all managed tools in `${REPO_ROOT}/.build/bin`, prepends that directory to `PATH`, and exports `REPO_ROOT`. This works both when `ap` is an installed binary and when invoked via `go run github.com/gke-labs/gke-labs-infra/ap@latest`. Task scripts should invoke managed tools directly by name (e.g. `protoc ...`) or via `ap tool <name> ...` rather than calling `go run github.com/gke-labs/gke-labs-infra/ap@latest ...` or downloading tools themselves.

Running a task script directly without `ap` on `PATH` fails (`ap: command not found`, or `env: 'ap': No such file or directory` for `#!/usr/bin/env -S ap bash`). Run tasks through `ap` (for example `go run github.com/gke-labs/gke-labs-infra/ap@latest generate <subtree>` or `go run github.com/gke-labs/gke-labs-infra/ap@latest bash dev/tasks/<script>`), or install `ap` onto `PATH`.

### Presubmits and CI

The `ap generate` command generates CI presubmit scripts (e.g., `ap-test`, `ap-lint`, `ap-build`, `ap-e2e`) in `dev/ci/presubmits/` using the `#!/usr/bin/env -S ap bash` shebang and direct `ap` invocations, and creates a unified GitHub Actions workflow at `.github/workflows/ci-presubmits.yaml`. Every job installs `ap` via `setup-ap` (using `./actions/setup-ap` with `version: ./ap` when `.ap/ap.yaml` sets `version: "!self"`, and the SHA-pinned `gke-labs/gke-labs-infra/actions/setup-ap` action with the configured `version` or `latest` otherwise). A task script's job suffix comes from the script's directory relative to the repository root (e.g. `autodeploy/dev/tasks/test-e2e` -> `ap-e2e-autodeploy`).

The generated workflow defines a concurrency group so that a new push to a pull request cancels superseded presubmit runs, while pushes to `main` and merge queue runs are never cancelled.

### Pinned Action Versions

The GitHub Actions used in generated workflows (`actions/checkout`, `actions/setup-go`, `actions/upload-artifact`, `actions/cache/restore`, `actions/cache/save`, `gke-labs/gke-labs-infra/actions/setup-ap`) are defined in `ap/pkg/generate/action.yml`, pinned to full commit SHAs with `# ratchet:` comments. Dependabot is configured in `.github/dependabot.yml` to monitor both `/` and `/ap/pkg/generate` in a single group, so a single pull request updates both `action.yml` and `.github/workflows/ci-presubmits.yaml` and no manual step is expected; if a Dependabot pull request ever updates only one of the two files, the fix is `ap generate`. When merged, `ap generate` automatically emits the updated action versions in subsequent workflow regenerations across all consuming repositories. Consumers should keep their own `github-actions` cooldown at 2 days or more, so that the generator is updated first.

### Presubmit Artifacts

Presubmit scripts may write anything to `$ARTIFACTS` (set to `/tmp/artifacts` in generated GitHub Actions jobs), and it is uploaded as `artifacts-<job>` upon job completion (even on failure). If no files are written, the upload step completes without producing warnings or errors. When `$ARTIFACTS` is set, `ap` also writes each leaf task's buffered output under `$ARTIFACTS/tasks/` (with subdirectories reflecting the task tree, e.g. `$ARTIFACTS/tasks/lint-repo/go-lints/go-lint-autodeploy/go-vet.log`, and numeric suffixes on name collisions); task names are free-form human-readable strings, and the first line of each log file is the task's human-readable name.

### Image Layer Caching in CI

When building container images inside GitHub Actions (`GITHUB_ACTIONS=true`), `ap` caches image layers in GitHub's Actions cache using a local BuildKit cache directory under the runner's temporary directory (`${{ runner.temp }}/ap-layer-cache`). Layer caches are restored before `ap-build` and saved only on pushes to the default branch after builds complete. Pull requests strictly restore layer caches and cannot write or overwrite cache entries. At export `ap` records per-step durations next to the image cache; on subsequent builds importing that cache, `ap` compares the time saved by cached steps against the cache cost (export time plus restore share), dropping and bypassing unprofitable image caches until their Dockerfile changes. Each image logs an `evaluated layer cache` line with the measured duration saved, duration cost, and whether the cache was kept or dropped. Outside GitHub Actions, layer caching is inactive and behavior is unchanged.

### Tool Caching in CI

The `actions/setup-ap` composite action caches `ap`'s managed tools subtree (`${AP_CACHE_DIR}/tools`, defaulting to `~/.cache/ap/tools`) across GitHub Actions runs using `ap tool cache-key --job "${GITHUB_JOB}"`. The key includes the job name, `GOOS`, and `GOARCH` in its prefix (`ap-tools-<job>-<os>-<arch>-<hash>`) and hashes `GOOS`, `GOARCH`, all resolved tool versions (from `.ap/*.yaml`, embedded `versions.yaml`, and per-module `govulncheck`), `go.mod`'s `go`/`toolchain` directives (ignoring unrelated `require` edits), and `.ap/go.yaml` `toolchain` settings. On default-branch pushes, `setup-ap` runs `actions/cache` with only the exact key (no fallback `restore-keys`, so invalidated keys start clean without accumulating superseded tool binaries, and `actions/cache`'s `post:` hook saves automatically on success). On pull requests and `merge_group` runs, `setup-ap` runs read-only `actions/cache/restore` with prefix fallback (`restore-keys`) and cannot write or overwrite cache entries. If an older pinned `ap` binary does not support `ap tool cache-key`, `setup-ap` logs a notice and skips caching. Local caching behavior outside GitHub Actions is unchanged.

### Output Atomicity and Verification

All generator outputs are written atomically. Generated files carry standard headers such as `# Code generated by ap generate. DO NOT EDIT.` or `// Code generated by ap generate. DO NOT EDIT.`.

Running `ap generate --verify` (or its alias `ap verify-generate`; the generated `dev/ci/presubmits/ap-verify-generate` presubmit runs `ap generate --verify //...`) appends a nonce marker (`ap-verify <nonce>`, or flips the trailing byte for binary/uncommentable files) to each generated file, reruns generation, requires byte-identical restoration and an unchanged `git status`, and verifies container plugin generate tasks in staging without modifying the working tree. Failure messages distinguish two causes:
- `was not regenerated (still carries perturbation marker)` (or `mutation` for binary files): the file carries a generated header, but no generator owns it (orphan). Wire up a generator, delete the file, or exempt legacy files with `generate.ignoreOrphans` in `.ap/ap.yaml`.
- `was modified by generation but differs from pre-run content`: the generator ran, so the committed file is stale. Run `ap generate //...` and commit the result.

In addition, `ap generate --audit-generated` (with `--strict`) audits the repository for generated files that lack a standard generated header.

**Regenerating after an `ap` release**: Repositories configured with `version: latest` in `.ap/ap.yaml` run `ap@latest` in CI. When a new `ap` release changes generated output (such as generated file headers or workflow templates), `ap-verify-generate` fails as expected until `ap generate //...` is rerun and committed.

## Deployment

The `ap deploy` command builds container images and applies Kubernetes manifests. Built images deployed with `:latest` are pinned by digest (`tag@sha256`) in applied manifests so redeploying always rolls pods to the new image.

Positional path arguments select what to deploy: `ap deploy <dir>` applies every manifest under any `k8s/` directory beneath `<dir>` (including example manifests), whereas `ap deploy <dir>/k8s/<file>.yaml` applies a single file and builds only the images that file references. `ap deploy <dir>/kustomization.yaml` builds the target with `kustomize build` and applies the generated YAML as a manifest, supporting ApplySet, namespace retargeting, image placeholders, and waiting for established CRDs. A kustomization target builds no container images for now. Positional targets can also be Git URLs (e.g. GitHub web links like `ap deploy https://github.com/org/repo/blob/branch/path` or `https://github.com/org/repo/tree/branch/path`, raw links like `ap deploy https://raw.github.com/org/repo/blob/branch/path`, or Kustomize-style syntax like `ap deploy https://github.com/org/repo//path?ref=branch`), which clone locally into `~/.cache/ap/git` and deploy the target from the clone.

When the current context is a kind cluster, `ap deploy` works with no `IMAGE_PREFIX`, building locally, loading images into the kind cluster using a unique content-addressed tag, and applying. Use `--cluster=kind://<name>` to target a specific kind cluster, or `--cluster=<context>` to target a kubeconfig context. Passing `-n <namespace>` retargets namespaced objects to the target namespace, logging which manifests were retargeted and any cluster-scoped objects applied as-is.

For non-kind clusters, configure building with a remote BuildKit daemon using `--buildkit-host` or the `BUILDKIT_HOST` environment variable (e.g. `k8s://namespace/service`). The shorthand `--buildkit-host k8s` or `BUILDKIT_HOST=k8s` expands to `k8s://autodeploy-system/buildkit`. The in-cluster BuildKit path uses a private unix socket and opens no local port, using the pinned `buildctl`. `IMAGE_PREFIX` defaults to `images.local`, which assumes the in-cluster image registry and its node agent. Pass `--skip-push` to skip pushing built images to the registry.

`ap deploy` applies manifests as written, apart from image references, the `-n` namespace, and opt-in content-hash suffixes; it does not install CRDs that the manifests do not contain, and it does not create Secrets.

Annotate a `ConfigMap` or `Secret` in plain manifests with `infra.labs.gke.io/hash-suffix: "true"` to append a deterministic 10-character SHA-256 content-hash suffix to its name (e.g. `app-config-<hash>`). Any annotation value other than `"true"` is an error. References in pod specs of `Deployment`, `DaemonSet`, `StatefulSet`, `Job`, `CronJob`, and `Pod` in the same namespace (`envFrom`, `env[].valueFrom`, `volumes[]` including `projected.sources[]` and volume `secretRef`, and `imagePullSecrets`) are rewritten to point to the suffixed name so configuration changes trigger a clean Kubernetes rollout. References from other resource kinds (such as `Ingress` TLS secrets, custom resources, or code reading a fixed name) are not rewritten, so only annotate objects consumed by pods; unannotated objects and kustomization targets are left untouched. `ap deploy` labels each suffixed object with `infra.labs.gke.io/hash-suffix-of: <original name>` and, after the apply and workload readiness wait succeed, removes superseded `ConfigMap` or `Secret` objects in the same namespace carrying that label. Nothing is removed if the rollout wait fails, if `--wait=false` is passed, or on `--dry-run`. Because superseded objects are removed after a successful deploy, `kubectl rollout undo` to a previous revision references a deleted `ConfigMap` or `Secret`; roll back by deploying the previous content again.

For example, to deploy a controller from a single manifest to a non-kind cluster using in-cluster buildkit and registry:

```bash
ap deploy path/to/k8s/controller.yaml -n my-namespace --cluster my-context --buildkit-host k8s
```

Pass `--applyset=[RESOURCE[.GROUP]/]NAME` to track deployments using the KEP-3659 ApplySet specification. `ap deploy` stamps `applyset.kubernetes.io/part-of: <id>` on every applied object and updates the pre-existing parent object with the ApplySet ID label, tooling version (`ap/<version>`), and `contains-group-kinds` (and `additional-namespaces` when applicable) annotations. The deploy fails if the parent does not exist, carries a conflicting tooling annotation, or is namespace-scoped without `--namespace`.

At the end of the rollout, `ap deploy` automatically waits in parallel for all applied Deployments, DaemonSets, and StatefulSets to be ready within a single overall timeout (`--timeout`, defaults to `5m`). On failure or timeout, `ap deploy` details which workloads were not ready, unavailable replicas, and pod container waiting reasons or termination messages. Pass `--wait=false` to skip waiting.

## End-to-End Testing (e2e)

If a root has `tests/e2e` Go tests, `ap e2e` runs `RUN_E2E=1 go test -v -count=1 -timeout 30m ./tests/e2e/...`. A `dev/tasks/test-e2e*` script at the same root runs before them and is for setup only (build a binary, prepare a cluster, free disk space); it must not run the Go tests itself, or they run twice.

## Configuration Files

The following files can be placed in the `.ap/` directory:

### headers.yaml

Configures the `fileheaders` check (part of `ap format`). It ensures files have the correct license and copyright headers.

**Note:** This file was previously named `file-headers.yaml`.

Example `.ap/headers.yaml`:
```yaml
license: apache-2.0
copyrightHolder: Google LLC
skip:
- "third_party/"
- "*.json"
skipGenerated: true
```

### go.yaml

Configures Go-specific tooling and linters.

Example `.ap/go.yaml`:
```yaml
# Top-level paths to skip during repository scanning and linting
skip:
  - "vendor/**"

gofmt:
  enabled: true

tidy:
  enabled: true

govet:
  enabled: true

govulncheck:
  enabled: true

lint:
  # Cross-cutting options across all linters (default: false)
  skipGenerated: false
  skipTests: false
  goos:
    - linux
    - darwin

  # Per-analyzer configurations (mode: error | warn | ignore)
  analyzers:
    unused:
      mode: error
      skipGenerated: true
    unusedparameters:
      mode: error
    testcontext:
      mode: warn
    replaceEmptyInterfaceWithAny:
      mode: warn
    testOnlyImports:
      mode: error
      packages:
        - github.com/google/go-cmp
    closeWriter:
      mode: error
      types:
        - "*bufio.Writer"
    droppedErrors:
      mode: error
      baseline: .ap/droppederrors-baseline.txt
      exclude:
        - fmt.Fprintln
      useDefaultExcludes: true
    deferInLoop:
      mode: error
    protoClone:
      mode: error
      skipGenerated: true
```

`go.yaml` options:
- `toolchain`: Pinned Go toolchain version (e.g. `toolchain: go1.27.3`). When running `ap tool go`, the version is resolved in the following order:
  1. The `toolchain` line of the nearest `go.mod` when run inside a module.
  2. The `go` line of the nearest `go.mod` when run inside a module.
  3. The `toolchain` setting in `.ap/go.yaml` if configured.
  4. The newest stable release in `ap/pkg/tool/go/versions.yaml`.
- `skip`: An optional list of glob patterns to ignore during repository scanning and linting (e.g. `vendor/**`).
- `tidy.enabled`: Boolean flag (default: `true`). When enabled, `ap generate` and `ap format` run `go mod tidy` alongside `gofmt` for each Go module in scope, and `ap lint` verifies that modules are tidy using `go mod tidy -diff`.
- `lint.goos`: An optional list of target `GOOS` platforms to check (e.g. `[linux, darwin]`), which overrides automatic detection; omit it for auto (automatically detects non-host GOOS targets referenced by in-scope Go files via filename suffixes and `//go:build` constraints).
- `lint.skipGenerated`: Cross-cutting boolean flag. When `false` (the default), generated code is linted unless a linter specifies its own default or per-linter override.
- `lint.skipTests`: Cross-cutting boolean flag. When `false` (the default), test code (`*_test.go`) is linted unless a linter specifies its own default or per-linter override.
- Analyzers and modes: Every check is configured under `lint.analyzers.<name>` and defaults to `mode: error` unless configured (except `testcontext` and `replaceEmptyInterfaceWithAny`, which default to `mode: warn`, `protoClone`, which defaults to `mode: warn` below `go 1.27.5` and switches to `mode: error` at `go 1.27.5` or newer, and `unusedparameters`, which is opt-in). Go analyzers can default to `warn` and switch to `error` automatically once a module's `go` directive in `go.mod` reaches a target version; an explicit `mode` in `.ap/go.yaml` takes precedence. Valid modes are `error`, `warn`, and `ignore`.
- Per-analyzer options under `lint.analyzers`:
  - `unusedparameters.mode`: Enables parameter checking in the `unused` analyzer (`error | warn | ignore`).
  - `testOnlyImports.packages`: List of package import paths permitted only in test files (`*_test.go`).
  - `closeWriter.types`: List of type names whose instances must check errors when closed.
  - `droppedErrors`: Checks for dropped errors (calls whose returned `error` is ignored). Supports `exclude` (additional functions/methods to exclude), and `useDefaultExcludes` (boolean, defaults to `true` to exclude standard library functions).
  - `protoClone`: Flags calls to `google.golang.org/protobuf/proto.Clone` when the imported `proto` package exports `CloneOf`, recommending `proto.CloneOf` instead. Defaults to `warn` below `go 1.27.5` and `error` from `go 1.27.5` onward. Skips generated files by default.
  - Baseline ratchet: `baseline:` is accepted on every analyzer section (`lint.analyzers.<check>.baseline: <path>`); the default file is `.ap/<analyzer>-baseline.txt`. Every analyzer uses a one-line format (`file:enclosingFunc:detail`, with the optional category field `droppederrors` writes). Running `ap lint --write-baseline` writes a baseline for each enabled analyzer that has findings (`ap lint droppederrors --write-baseline` still works). Matched findings are suppressed, and stale entries are reported so they can be removed and the baseline ratchets toward zero. This is the way to adopt a check at `mode: error` in a repo with existing findings, instead of `mode: warn`.

### proto.yaml

Configures protobuf compiler (`protoc`) and plugin pinning for `ap tool protoc`.

Example `.ap/proto.yaml`:
```yaml
protoc: "36.2"
plugins:
  protoc-gen-go: "v1.36.12"
  protoc-gen-go-grpc: "v1.6.2"
```

- `protoc`: Pinned version of the `protoc` compiler (e.g. `"36.2"` or `"latest"`). When `.ap/proto.yaml` is absent or `protoc` is omitted/`"latest"`, `ap` selects the newest entry in `ap/pkg/tool/protoc/versions.yaml` allowed by the nearest `go.mod`.
- `plugins`: Map of protobuf plugin names to pinned version tags (e.g. `protoc-gen-go: "v1.36.12"`), or `<go-module>@<version>` for custom Go plugins. When omitted or `"latest"`, known plugins (`protoc-gen-go`, `protoc-gen-go-grpc`) resolve from `versions.yaml` gated by `go.mod`.
- Plugin auto-installation: `ap tool protoc` (and the `protoc` symlink) infers required Go plugins from `--<name>_out` (excluding protoc built-ins like `cpp`, `java`, `python`) and bare `--plugin=protoc-gen-<name>` flags, installs them into `${AP_CACHE_DIR}/tools/plugins/protoc-gen-<name>/<version>/bin`, prepends those directories to `PATH` for the invocation, and adds `-I.` (when no `-I`/`--proto_path` is passed) plus `-I<protoc-include>` for well-known types. Declare custom Go plugins in `.ap/proto.yaml` as `protoc-gen-<name>: <module>@<version>`.
- `ap tool protoc` does not auto-install plugins given an explicit binary path via `--plugin=protoc-gen-<name>=<path>`, `--plugin=<path>`, or space-separated `--plugin <value>`, even when a matching `--<name>_out` flag is present.
- Versions listed in `ap/pkg/tool/protoc/versions.yaml` resolve offline with SHA-256 asset digest verification without network round-trips to GitHub; unlisted versions fall back to the GitHub API with a warning.

Example executable `dev/tasks/generate-proto` paired with `.ap/proto.yaml` above:
```bash
#!/bin/bash
set -o errexit
set -o nounset
set -o pipefail

ap tool protoc \
  --go_out=. --go_opt=module=github.com/example/myrepo \
  --go-grpc_out=. --go-grpc_opt=module=github.com/example/myrepo \
  api/v1/service.proto
```
Running `ap generate` executes `dev/tasks/generate-proto`, formats the generated code, and emits `dev/ci/presubmits/ap-verify-generate` so CI verifies that committed `.pb.go` files stay up to date.

### docker.yaml

Configures Docker CLI and docker-buildx pinning for `ap tool docker`, `ap tool docker-buildx`, and `ap deploy`.

Example `.ap/docker.yaml`:
```yaml
docker: "29.9.2"
buildx: "0.38.1"
```

- `docker`: Pinned version of the Docker CLI binary (defaults to the newest version in `versions.yaml`, e.g. `"29.9.2"`).
- `buildx`: Pinned version of the `docker-buildx` binary (defaults to the newest version in `versions.yaml`, e.g. `"0.38.1"`).
- Pinned binaries are downloaded and cached in `~/.cache/ap/tools/`.
- `ap deploy` and `ap build` automatically use these pinned versions rather than whatever version happens to be on the system PATH.

### kind.yaml

Configures `kind` pinning for `ap tool kind` and test harnesses.

Example `.ap/kind.yaml`:
```yaml
kind: "v0.33.0"
```

- `kind`: Pinned version of the `kind` binary (defaults to the newest version in `versions.yaml`, e.g. `"v0.33.0"`).
- Pinned binaries are downloaded and cached in `~/.cache/ap/tools/kind/<tag>/bin/`.
- Test harnesses and `ap tool kind` automatically use this pinned version without requiring a manual download.

### helm.yaml

Configures `helm` pinning for `ap tool helm`.

Example `.ap/helm.yaml`:
```yaml
helm: "v4.3.2"
```

- `helm`: Pinned version of the `helm` binary (defaults to the newest version in `versions.yaml`, e.g. `"v4.3.2"`).
- Pinned binaries are downloaded and cached in `~/.cache/ap/tools/helm/<tag>/bin/`.
- `ap tool helm` automatically uses this pinned version without requiring a manual download.

### kubectl.yaml

Configures `kubectl` pinning for `ap tool kubectl`.

Example `.ap/kubectl.yaml`:
```yaml
kubectl: "v1.37.2"
```

- `kubectl`: Pinned version of the `kubectl` binary (defaults to the newest version in `versions.yaml`, e.g. `"v1.37.2"`).
- Pinned binaries are downloaded and cached in `~/.cache/ap/tools/kubectl/<tag>/bin/`.
- `ap tool kubectl` automatically uses this pinned version without requiring a manual download.

### kustomize.yaml

Configures `kustomize` pinning for `ap tool kustomize`.

Example `.ap/kustomize.yaml`:
```yaml
kustomize: "v5.8.3"
```

- `kustomize`: Pinned version of the `kustomize` binary (defaults to the newest version in `versions.yaml`, e.g. `"v5.8.3"`).
- Pinned binaries are downloaded and cached in `~/.cache/ap/tools/kustomize/<tag>/bin/`.
- `ap tool kustomize` automatically uses this pinned version without requiring a manual download.

### buildctl.yaml

Configures `buildctl` pinning for `ap tool buildctl`.

Example `.ap/buildctl.yaml`:
```yaml
buildctl: "v0.34.2"
```

- `buildctl`: Pinned version of the `buildctl` binary (defaults to the newest version in `versions.yaml`, e.g. `"v0.34.2"`).
- Pinned binaries are downloaded and cached in `~/.cache/ap/tools/buildctl/<tag>/bin/`.
- `ap tool buildctl` automatically uses this pinned version without requiring a manual download.

### govulncheck.yaml

Configures `govulncheck` pinning for `ap tool govulncheck` and `ap lint`.

Example `.ap/govulncheck.yaml`:
```yaml
govulncheck: "v1.11.0"
```

- `govulncheck`: Pinned version of `golang.org/x/vuln/cmd/govulncheck` (defaults to the newest compatible version in `versions.yaml`, e.g. `"v1.11.0"`).
- Pinned binaries are built with the module's resolved Go toolchain and cached in `~/.cache/ap/tools/govulncheck/<version>/<go-version>/bin/`.
- `ap tool govulncheck` and `ap lint` use this cached binary and still query `vuln.go.dev` at runtime for advisories.

### Updating Tool Versions

Run `ap tool update-versions` to refresh baked-in release tables (`ap/pkg/tool/protoc/versions.yaml`, `ap/pkg/tool/docker/versions.yaml`, `ap/pkg/tool/buildctl/versions.yaml`, `ap/pkg/tool/govulncheck/versions.yaml`, `ap/pkg/tool/helm/versions.yaml`, `ap/pkg/tool/kind/versions.yaml`, `ap/pkg/tool/kubectl/versions.yaml`, `ap/pkg/tool/kustomize/versions.yaml`, and `ap/pkg/tool/go/versions.yaml`) with verified checksums. Flags allow skipping individual tools (all default to `true`): `--protoc`, `--docker`, `--buildx`, `--buildctl`, `--govulncheck`, `--helm`, `--kind`, `--kubectl`, `--kustomize`, and `--go` (e.g. `ap tool update-versions --docker=false` skips the slower Docker tarball downloads).

### Tool Default Version Gating

A release entry in a tool's `versions.yaml` table, or a plugin entry under `plugins:` in `ap/pkg/tool/protoc/versions.yaml`, can optionally set `minGoVersion` (for example `minGoVersion: "go1.27.5"`). When resolving a default tool or `protoc` plugin version (omitted or `"latest"` in `.ap/<tool>.yaml` or `.ap/proto.yaml`), `ap` reads the `go` directive from the nearest `go.mod` (ignoring any `toolchain` directive) and selects the newest entry whose `minGoVersion` is satisfied or unset. Outside a Go module (no `go.mod` or no `go` directive), gated entries are skipped and `ap` selects the newest ungated entry (falling back to the oldest entry if every entry is gated). Explicit version pins in `.ap/<tool>.yaml` or `.ap/proto.yaml` take precedence and resolve any entry regardless of Go version, and `ap tool update-versions` merges newly discovered versions without dropping older entries or existing `minGoVersion` gates.

### Tool Installation and Busybox Dispatch

Invoke managed tools (`buildctl`, `docker`, `docker-buildx`, `go`, `govulncheck`, `helm`, `kind`, `kubectl`, `kustomize`, `protoc`) either directly via `ap tool <name> [--] [args...]` or through busybox symlinks on `PATH`. `ap` caches downloaded tool binaries under `${AP_CACHE_DIR}/tools/` (default `~/.cache/ap/tools/`).

When invoked under a managed tool's name, `ap` behaves as `ap tool <name> -- <args...>` and uses `syscall.Exec` on Unix so signals, stdio, and exit codes pass straight through. Running `ap tool install [dir]` installs `ap` and creates symlinks for all registered tools in `${REPO_ROOT}/.build/bin` (or `${AP_CACHE_DIR}/bin` outside a repository) or in a specified directory on `PATH`. Before executing any discovered task script (`dev/tasks/test-*`, `test-e2e*`, `build-*`, `generate-*`, `format-*`, `lint-*`), `ap` populates `${REPO_ROOT}/.build/bin` and prepends it to `PATH`. Use `#!/usr/bin/env -S ap bash` with bare tool names (e.g. `protoc`) for standalone scripts so `./dev/tasks/<script>` also works directly whenever `ap` is on `PATH`; use `ap tool <name>` in plain `#!/bin/bash` scripts or ad-hoc commands when not relying on `ap bash` or busybox symlinks. Task scripts should never download tools themselves or invoke `go run .../ap@latest`, and Go tasks obtain pinned tools through the task context rather than calling installers.

### ap.yaml

General configuration for `ap` itself.

Example `.ap/ap.yaml`:
```yaml
version: "v0.1.0"
test:
  race: true
  architectures:
    - amd64
    - arm64
presubmits:
  skipIfOnlyChanged:
  - docs/*
  - README.md
generate:
  ignoreOrphans:
    - "legacy/*.pb.go"
  auditPaths:
    - "pkg/**"
    - "cmd/**"
  auditGenerated: true
```

`version` pins the version of `ap` installed by `setup-ap` in generated workflows.
It accepts `!self` (to use `./actions/setup-ap` with `version: ./ap` within this repository), `latest`
(to float to the latest release), or a valid Go module version string (such as
`v0.1.0` or a pseudo-version like `v0.0.0-20261024111447-4ab120e48572`). Branch
names and commit hashes are rejected on purpose.

`test.race` is an optional boolean flag. When set to `true`, `ap test` runs Go unit
tests under the data race detector (`-race`) by default. This also ensures generated
presubmit jobs (`ap-test`) run tests under the race detector. Pass `--test.race=false` to
bypass the race detector for an individual invocation.

`test.architectures` is an optional list of CPU architectures (`amd64`, `arm64`)
for generated GitHub Actions unit test jobs in `.github/workflows/ci-presubmits.yaml`.
When omitted, `ap generate` emits a single `ap-test` job on `ubuntu-latest` (`amd64`).
Configuring `arm64` emits an `ap-test-arm64` job on `ubuntu-24.04-arm` running
`./dev/ci/presubmits/ap-test` and uploading `artifacts-ap-test-arm64`.

`presubmits.skipIfOnlyChanged` is an optional list of bash case globs
matched against each repo-relative changed path (`*` also matches `/`).
When every file changed by a pull request matches one of the patterns,
the generated presubmit scripts exit early but successfully, so
required status checks stay green without paying for a full run (a
`paths:` filter on the workflow would instead leave required checks
pending forever). The guard fails open — shallow history or a
non-merge HEAD falls through to a full run — and push / merge_group
events always run everything, so a merge queue remains a complete
gate. Only list paths no presubmit output depends on.

`generate.ignoreOrphans` is an optional list of glob patterns to ignore
when verifying generator coverage, for legacy generated files that do not
yet have a generator.

`generate.auditPaths` is an optional list of glob patterns to restrict
candidate files evaluated by `ap generate --audit-generated`. When omitted,
all eligible files across the repository are audited.

`generate.auditGenerated` is a boolean flag. When set to `true`, `ap generate`
generates `dev/ci/presubmits/ap-audit-generated` (which runs
`ap generate --audit-generated --strict`), adding an automated presubmit check
that fails if any generated file lacks a standard generated code header.

### plugins.yaml

Configures plugins for extensible build tooling.

Plugins communicate with `ap` using gRPC over stdio (`ap.plugin/v1alpha1`). When a plugin starts, `ap` discovers capabilities via the `Describe` RPC, streams repository view files as `FileChunk` messages over the bi-directional `RunTask` stream, receives streamed task logs and output chunks, and safely writes outputs via `fileutils.UntrustedRoot`. Files travel over the stream; no mounts are required.

#### Sandbox Backends and Requirements

- **`image:` plugins run through the clix sandbox library**: `ap` launches remote container images through `github.com/gke-labs/clix/sandbox` rather than requiring Docker directly.
- **Backend Auto-Detection**: `ap` automatically detects the sandbox backend to use. It tests backends in a fixed order:
  1. `docker`: Used whenever a Docker engine answers on the host.
  2. `apple-container`: Used on macOS when the `container` CLI is installed.
  3. `chroot`: Used on Linux when user namespaces or root privileges are available.
  4. `proot`: Used on Linux when `proot` is installed on `PATH`.
  - Detection is entirely automatic: `ap` does not read `CLIX_SANDBOX`, and there is no flag or configuration key.
  - If no backend works on the host, `ap` fails with an actionable error listing every backend tried and why each failed.
- **Network Isolation Guarantee**: Plugins default to running offline without network access (`network: none` in the sandbox). Where a backend cannot guarantee network isolation, the run fails with an error naming the plugin and the backend reason.
- **`dockerfile:` plugins require Docker**: Plugins defined with `dockerfile:` are built into the local Docker engine and referenced by local image ID, which non-Docker backends cannot access. On a host without Docker, a `dockerfile:` plugin fails with an error stating that Docker is required and naming the plugin; `image:` plugins continue to work using other available sandbox backends.

Example `.ap/plugins.yaml`:
```yaml
plugins:
  astro:
    image: ghcr.io/gke-labs/astro-builder@sha256:4b22262d5395690dfa3...
    network: false
  local-tool:
    dockerfile: images/local-builder/Dockerfile
    network: false
```

- `plugins`: Map of plugin names to declarations.
- `image`: Remote container image pinned immutably by digest (`<repo>@sha256:...`). Either `image` or `dockerfile` must be specified, but not both.
- `dockerfile`: Path relative to the repository root (e.g. `images/local-builder/Dockerfile`) or a Git URL (e.g. `https://github.com/gke-labs/gke-labs-infra/blob/<commit>/ap/images/ap-plugin-astro/Dockerfile`) to a Dockerfile built automatically before discovery using that repository's root as the build context. When a Git URL is specified, the repository is fetched at the resolved commit into the cache (under `AP_CACHE_DIR`) and built using that repository's root as context, allowing plugins whose images are built from their own repository's sources to be used from anywhere else. When pinned to a full commit SHA, `ap` resolves the URL offline without contacting the remote once the image is built; when using a moving reference (such as a branch or tag), `ap` contacts the remote on discovery to verify the reference has not moved. Plugin images built from a Dockerfile follow the same builder settings as other images (local Docker buildx or remote BuildKit via `BUILDKIT_HOST` or `--buildkit-host`). Either `image` or `dockerfile` must be specified, but not both.
- `network`: Boolean flag (default `false`). When `true`, authorizes network access for the plugin if the plugin also declares that it requires network access.
- `enabled`: Optional boolean flag. When `false`, disables the plugin (useful in subtree `.ap/plugins.yaml` overrides).

Plugins declare their activation patterns as repository-relative paths (e.g. `**/astro.config.*`, `docs/astro.config.*`; a bare name matches only at the top level).

#### Astro Plugin

The Astro plugin builds static documentation sites (including Astro with Starlight) in an isolated container without requiring Node.js on the host. It activates automatically in each directory containing an Astro config matching `**/astro.config.*` and runs during `ap build`, outputting the built site to `dist/` under that directory.

Example `.ap/plugins.yaml`:
```yaml
plugins:
  astro:
    dockerfile: https://github.com/gke-labs/gke-labs-infra/blob/<commit>/ap/images/ap-plugin-astro/Dockerfile
    network: false
```

When declaring the Astro plugin by Git URL, `ap` fetches the repository at the specified commit into `AP_CACHE_DIR` and builds the plugin image with the root of that repository as the build context. This provides `go.mod`, `ap/`, and the plugin's npm dependencies (`package.json`, `package-lock.json`) in the build context so the image builds successfully from any repository.

**Supplying and Pinning Dependencies**: The builder image defines its Node.js environment and pins npm dependencies using `package.json` and `package-lock.json` alongside `ap/images/ap-plugin-astro/Dockerfile`. When built via `dockerfile:`, `ap` runs `npm ci` during image build using the repository root as context, ensuring that dependencies are hermetically locked to the repository commit. To supply custom integrations or pin updated dependency versions, modify the `package.json` and `package-lock.json` files alongside the Dockerfile. The container executes with `--network none`, ensuring that builds are strictly offline and hermetic.

## Usage

Run `go run ap/main.go` or build the binary.

```bash
ap <command>
```

### GitHub Action (`setup-ap`)

The composite action at `actions/setup-ap` installs `ap` and adds it to `PATH` so GitHub Actions steps and scripts with `#!/usr/bin/env -S ap bash` can invoke `ap` directly.

```yaml
- uses: actions/setup-go@<sha>
  with:
    go-version-file: go.mod
- uses: gke-labs/gke-labs-infra/actions/setup-ap@<ref>
  with:
    version: latest # default; accepts a module version, commit, or local path such as ./ap
```

Run `actions/setup-go` earlier in the job because `setup-ap` currently installs from source via `go install`. It retries `go install` with bounded exponential backoff (up to 4 attempts) to handle transient module proxy or sumdb timeouts, adds `GOBIN` (or `$(go env GOPATH)/bin`) to `GITHUB_PATH`, prints `ap version`, and caches `${AP_CACHE_DIR}/tools` using `ap tool cache-key` (`actions/cache` on default-branch pushes; read-only `actions/cache/restore` with prefix fallback on pull requests and `merge_group`).

### Task Output

Every leaf task runs with buffered stdout/stderr. At default verbosity, `ap` prints a single status line per task (`=== <name> (ok|FAILED, 1.2s)`) and prints captured output only for tasks that failed. For tasks that passed, warning-level log lines are printed after the per-task status line while ordinary output remains hidden. Use `-v=1` (or higher) to also print the output of successful tasks.

The `ap e2e` command prints leaf task output at default verbosity, ensuring test results (such as `--- PASS` lines) remain visible in job logs.

When `ARTIFACTS` is set (for example, in CI workflows where it points to `/tmp/artifacts`), every leaf task writes its buffered output under `$ARTIFACTS/tasks/` (with subdirectories reflecting the task tree, e.g. `$ARTIFACTS/tasks/lint-repo/go-lints/go-lint-autodeploy/go-vet.log`, and numeric suffixes resolving collisions) regardless of whether the task passed or failed. Task names are free-form human-readable strings, and the first line of each log file records the task's human name. This preserves complete task execution logs for post-run analysis and artifact downloads.

### Task Logging

Tasks should log via `scoped.Log(ctx)`, which returns a `scoped.Logger` writing into that leaf task's output buffer (command-level lines use the same form). Log messages should be constant strings with structured key/value pairs (`log.Info("msg", "key", "val")`, `log.Warn("msg", ...)`, `log.Error("msg", "error", err)`). The seven named levels and their `-v` values are: `Error`, `Warn`, and `Info` are always shown (`-v=0`), `Debug` shows at `-v=1`, `Fine` at `-v=2`, `Finer` at `-v=3`, and `Finest` at `-v=4`. Because task log lines and command outputs share the same buffer, log lines stay synchronized with command output and follow the unified task output policy.

For built images, `ap` logs a summary line at default verbosity: `built image image=<image> builder=<builder> duration=<duration>` (with `sent=<bytes>` when built with `buildctl`). The builder is `docker` or the buildkit host (`k8s://namespace/service`). For `buildctl`, `bytes` is the build-context transfer total sent from the workstation, parsed from its progress stream. For Docker, the `sent` key is omitted because Docker buildx does not expose pushed-layer transfer totals.

Commands:
- `init`: Initialize `.ap/` configuration for a repository
- `ls`: List discovered tasks under the selected subtree
- `test`: Run tests (supports `--test.race` to run unit tests under the Go data race detector)
- `e2e`: Run e2e tests
- `lint`: Run linting tasks: go vet, govulncheck, go mod tidy -diff, the ap analyzers (`unused` [error], `testcontext` [warn], `replaceEmptyInterfaceWithAny` [warn], `testonlyimports` [error], `droppederrors` [error], `closewriter` [error], `deferinloop` [error], `protoclone` [warn; error at go 1.27.5+]), and repository-local analyzers from `dev/linters/` (if `dev/linters/main.go` exists, built once and run via `go vet -vettool` on every other linted Go module)
- `build`: Build artifacts. Positional targets can be subtree directories (building all images and build tasks beneath them) or specific image directories (`<parent>/images/<name>` containing a `Dockerfile`, building exactly that image with the repository root as the build context). Multiple targets build the union of specified images and subtrees.
- `deploy`: Deploy artifacts
- `generate`: Run generation tasks (runs legacy `dev/tasks/generate-*` scripts, `go generate ./...` in modules that contain `//go:generate` directives, container plugin generate tasks, and built-in presubmit/workflow generators; supports `--verify` to prove generators restore perturbed outputs and verify plugin generate tasks against the checkout, `--audit-generated` to find generated files lacking headers, and `--strict`)
- `format`: Run formatting tasks
- `bash`: Run a bash script from the repository root with managed tools on PATH (use as `#!/usr/bin/env -S ap bash`, requires coreutils 8.30+)
- `versionbump`: Bump project versions (e.g. Go)
- `serve`: Start the sandbox server
- `alpha`: Experimental commands (e.g. `alpha sandbox`)
- `version`: Print version information
- `tool buildctl`: Run buildctl with pinned binary
- `tool docker`: Run docker with pinned binary and buildx plugin
- `tool docker-buildx`: Run docker-buildx with pinned binary
- `tool helm`: Run helm with pinned binary
- `tool kind`: Run kind with pinned binary
- `tool kubectl`: Run kubectl with pinned binary
- `tool kustomize`: Run kustomize with pinned binary
- `tool protoc`: Run protoc with pinned binary and language plugins
- `tool go`: Run go with pinned toolchain (GOROOT set to install directory, GOTOOLCHAIN=local)
- `tool govulncheck`: Run govulncheck with pinned binary
- `tool cache-key`: Print managed tools cache path, exact key, and prefix restore-key for CI caching (`--job`)
- `tool install`: Install symlinks for managed tools pointing to `ap` (default: `${REPO_ROOT}/.build/bin` in a repository, or `AP_CACHE_DIR/bin`)
- `tool update-versions`: Update baked-in tool release versions and checksums in versions.yaml (supports `--protoc`, `--docker`, `--buildx`, `--buildctl`, `--govulncheck`, `--helm`, `--kind`, `--kubectl`, `--kustomize`, `--go`)
