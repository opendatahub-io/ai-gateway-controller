# PR Build Validation

Simulates the ODH Konflux pull-request build for this repository and proves the
`RELATED_IMAGE_ODH_AI_GATEWAY_CONTROLLER_IMAGE` wiring through a pinned
`ai-gateway-operator`.

## What runs

| Job | Proves |
|---|---|
| Check Relevant Changes | Path gate from Dockerfile / `.tekton` build inputs (no title/label bypass) |
| Hermetic Build Preflight | `go.sum` complete enough for offline `./cmd/manager` (`GOPROXY=off`) |
| Build Container Image | ODH `Dockerfile` builds; staged `/config/manifests/*` present; non-root entrypoint |
| Operator Kind Smoke | Pinned AIGO reconciles `AIGateway` and renders the PR image on `ai-gateway-controller` |
| Build Validation Summary | Aggregate required check — only this name should be required in branch protection |

Local:

```bash
./hack/scripts/validate-build.sh static
./hack/scripts/validate-build.sh hermetic
./hack/scripts/validate-build.sh image
./hack/scripts/validate-build.sh operator-smoke   # needs docker (or CONTAINER_TOOL), kind, kubectl, kustomize, git, openssl
```

## Already covered elsewhere (not duplicated)

- Unit / envtest / `make binary` — `.github/workflows/ci.yml`
- Praxis vendor drift (`make get-manifests`) — `verify-manifests` in `ci.yml`
- Generated API CRDs — `verify-api-manifests` in `ci.yml`
- API contract CRD compatibility — `api-contract.yml`
- kube-linter — `docs/kube-linter.md` / `.github/workflows/kube-linter.yml`

## Build variants

| Variant | Dockerfile | Hermetic | Platforms | Covered here |
|---|---|---|---|---|
| ODH Konflux PR | `Dockerfile` | `false` (pipeline default) | `linux/x86_64` | Yes |
| RHOAI / RHDS | `Dockerfile.konflux` | `true` + `gomod` prefetch | x86_64 + arm64 | **Gap** (`registry.redhat.io`) |

## Operator consumer

Images are deployed by `opendatahub-io/ai-gateway-operator` via
`RELATED_IMAGE_ODH_AI_GATEWAY_CONTROLLER_IMAGE` → `params.env` key
`ai-gateway-controller-image` (`ApplyParams` / `os.Getenv`).

Kind smoke pins:

```text
OPERATOR_REF=09263d623043a5557bcf308326029bfa53f0b793
```

Bump deliberately when the AIGO deploy contract changes.

## Platform operator handoff (not in this PR)

`DataScienceCluster` / `AIGatewayReady` are reconciled by
`opendatahub-operator` (`component: aigateway`, `tests/e2e/aigateway_test.go`).

- Suite: registered (`tests/e2e/aigateway_test.go`)
- Kind target `make e2e-test-xks`: still hardcoded `E2E_TEST_COMPONENT="kserve"` — **aigateway not included**
- Follow-up: add `aigateway` to that Kind target / paths filter in `opendatahub-operator`

Do not treat a green Build Validation Summary as DSC coverage.

## Historical evidence and coverage limits

Only representative onboarding evidence is listed for this lane.

| Evidence | Classification | Coverage |
|---|---|---|
| Incomplete Go module / `go.sum` → Konflux offline build fails | Build-time | Hermetic preflight + image build |
| Hardcoded controller image vs `RELATED_IMAGE_*` (disconnected / deploy QE) | Packaging / deploy | Operator Kind smoke asserts rendered Deployment image equals the PR tag |
| Praxis related-image / ConfigMap env QE | Packaging | Partial — smoke asserts controller image wiring; praxis RELATED_IMAGE stays at the operator pin |

### Not covered

- `Dockerfile.konflux` / `registry.redhat.io` entitlement and multi-arch execution.
- Cross-repo pin skew (operator catalog vs controller flags / RBAC) and promotion
  merge conflicts on downstream Dockerfiles.
- Rendered-manifest schema validation and applied-vs-deployed RBAC identity
  closure (not duplicated here; see `api-contract` / `verify-manifests` /
  kube-linter lanes).
- `DataScienceCluster` / `AIGatewayReady` and other platform-operator conditions
  (`opendatahub-operator` Kind still filters to KServe; see handoff above).
- Full `test/kind-env` / group-test / request-path QE and peer product install.

## Fault injection

Recorded on a throwaway branch then reverted. Each **fail-closed** check must go
red on its injection and green on clean HEAD. Operator Kind smoke only
fail-closes on rendered controller image wiring; ownerReference / status /
restartCount are soft diagnostics without recorded injections.

| Check | Injection | Expected failure (verbatim) |
|---|---|---|
| Hermetic | Strip `github.com/go-logr/logr` lines from `go.sum` | `missing go.sum entry for module providing package github.com/go-logr/logr` under `GOPROXY=off` |
| Static / image path | `mv config/manifests/consumer-portal /tmp/...` | `❌ Dockerfile COPY source missing: config/manifests/consumer-portal` |
| Operator smoke (image wiring) | `FAULT_RELATED_IMAGE=quay.io/opendatahub/odh-ai-gateway-controller:not-the-pr` | `❌ rendered image 'quay.io/opendatahub/odh-ai-gateway-controller:not-the-pr' != PR image 'quay.io/opendatahub/odh-ai-gateway-controller:pr-validation'` |

## Branch protection

Require only **Build Validation Summary**. Do not require the leaf jobs: skipped leaves count as success for required checks.
