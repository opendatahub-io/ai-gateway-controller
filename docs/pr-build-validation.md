# PR Build Validation

Simulates the ODH Konflux pull-request build for this repository and proves the
`RELATED_IMAGE_ODH_AI_GATEWAY_CONTROLLER_IMAGE` wiring through a pinned
`ai-gateway-operator`.

Tracking: [RHAI-138576](https://issues.redhat.com/browse/RHAI-138576).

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
./scripts/validate-build.sh static
./scripts/validate-build.sh hermetic
./scripts/validate-build.sh image
./scripts/validate-build.sh operator-smoke   # needs docker (or CONTAINER_TOOL), kind, kubectl, kustomize, git, openssl
```

## Already covered elsewhere (not duplicated)

- Unit / envtest / `make binary` — `.github/workflows/ci.yml`
- Praxis vendor drift (`make get-manifests`) — `verify-manifests` in `ci.yml`
- Generated API CRDs — `verify-api-manifests` in `ci.yml`
- API contract CRD compatibility — `api-contract.yml`
- kube-linter — [RHAI-138192](https://issues.redhat.com/browse/RHAI-138192) (separate onboarding)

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

## Jira evidence

Searched with `jira-cli` against `https://redhat.atlassian.net` (login `yqin@redhat.com`).

Components that return real work: **AI Gateway**, **Model as a Service** / MaaS-tagged issues.
`project = RHAI` and `project = RHOAIENG` both accessible.

### Historical failures this catches

| Ticket | Failing test / symptom | Class | Covered by | Proof |
|---|---|---|---|---|
| RHAI-130509 | Konflux: `no required module provides package .../api/inference/v1alpha1` | Build-time | Hermetic preflight + image build | Inject missing module import / incomplete `go.sum`; offline build fails |
| RHAI-129599 | Hardcoded image vs RELATED_IMAGE for disconnected | Packaging | Operator Kind smoke (`RELATED_IMAGE_ODH_AI_GATEWAY_CONTROLLER_IMAGE`) | Inject wrong RELATED_IMAGE value; rendered Deployment image ≠ PR tag |
| RHOAIENG-101679 / RHOAIENG-100332 | `test_ai_gateway_controller_pods_running` / deployment available | Packaging / deploy | Operator Kind smoke (Deployment appears + image wiring) | Fault-inject RELATED_IMAGE; assertion `rendered != PR image` |
| RHOAIENG-101684 / RHOAIENG-100337 | `test_ai_gateway_controller_praxis_image_env_from_configmap` | Packaging | Partial — smoke asserts controller image env path; praxis RELATED_IMAGE left at pin default | Documented limit |

### Historical failures this does not catch

| Ticket | Symptom | Why not | Follow-up |
|---|---|---|---|
| RHAI-134743 | CrashLoop: `--metrics-secure` on older image | Cross-repo pin skew; current binary **tolerates** unknown flags (RHAI-15815). Kind smoke uses one pin + PR image, not catalog skew | Operator / catalog pin process |
| RHAI-129999 | `--praxis-image` rename vs operator manifest | Same cross-repo class; flag rename already healed in-tree | AIGO manifest pin bumps |
| RHAI-135743 | ClusterRole missing `maasmodelrefs` RBAC → late crash | Multi-repo RBAC pin; informer 403 after probes pass | AIGO + odh-operator pin; not image build |
| RHAI-59026 | `Dockerfile.konflux` / `registry.redhat.io` unpullable on ODH | Explicit v1 gap | Downstream entitlement / separate RHDS job |
| RHAI-138969 | Upstream auto-merge conflict on `Dockerfile.konflux` | Git merge, not build graph | Promotion workflow |
| RHAI-136224 / RHAI-23355 | `test_maas_condition_in_dsc` / aigateway e2e blockers | DSC / platform reconcile | `opendatahub-operator` Kind `E2E_TEST_COMPONENT` |
| RHOAIENG-101680+ | Full MaaS governance / request-path QE | Out of scope for build simulator | group-test / `test/kind-env` |

## Fault injection

Recorded on a throwaway branch then reverted. Each check must go red on its injection and green on clean HEAD.

| Check | Injection | Expected failure (verbatim) |
|---|---|---|
| Hermetic | Strip `github.com/go-logr/logr` lines from `go.sum` | `missing go.sum entry for module providing package github.com/go-logr/logr` under `GOPROXY=off` |
| Static / image path | `mv config/manifests/consumer-portal /tmp/...` | `❌ Dockerfile COPY source missing: config/manifests/consumer-portal` |
| Operator smoke | `FAULT_RELATED_IMAGE=quay.io/opendatahub/odh-ai-gateway-controller:not-the-pr` | `❌ rendered image 'quay.io/opendatahub/odh-ai-gateway-controller:not-the-pr' != PR image 'quay.io/opendatahub/odh-ai-gateway-controller:pr-validation'` |

## Branch protection

Require only **Build Validation Summary**. Do not require the leaf jobs: skipped leaves count as success for required checks.
