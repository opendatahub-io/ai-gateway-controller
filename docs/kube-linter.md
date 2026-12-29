# kube-linter manifest validation

Evidence-based PR lint for the manifests this repository ships. Canonical
local and CI command:

```bash
make lint-manifests
```

Custom-check fixture controls (positive must fire; negative must stay silent):

```bash
make lint-kube-linter-fixtures
# or: bash test/kube-linter/custom-checks.sh
```

Pins: kube-linter `v0.8.3` (`golang.stackrox.io/kube-linter`), Kustomize
`v5.8.1` (`sigs.k8s.io/kustomize/kustomize/v5`). Findings fail closed
(`KUBE_LINTER_FAIL_ON_FINDINGS=true`). There is no per-profile advisory override.

## Scope

| Profile | Root | Provenance |
| --- | --- | --- |
| `controller-self-default` | `config/self/default` | `make install`; ai-gateway-operator vendors `config/self` (`SourcePath: default`) |
| `external-model-odh` | `config/manifests/external-model/overlays/odh` | Controller `--manifest-path` default; composes vendored `praxis-extproc/overlays/odh` |
| `consumer-portal-base` | `config/manifests/consumer-portal/base` | OIDC auth-proxy; namespace/image substituted at Render |
| `consumer-portal-openshift` | `config/manifests/consumer-portal/openshift` | OpenShift sign-in overlay on the same base |

Out of scope: `test/**` Kind/e2e fixtures, samples, generated output, and
standalone `praxis-extproc` bases (lint the composed ODH overlay only).

Covered inventory (render inputs under those roots): `config/self/{crd,default,manager,rbac,monitoring}`,
`config/manifests/external-model/overlays/odh` (+ vendored ExtProc via that overlay),
`config/manifests/consumer-portal/{base,openshift}`.

## Check selection

Adapted from the OpenDataHub operator baseline
([`.kube-linter.yaml` @ `4558b260`](https://github.com/opendatahub-io/opendatahub-operator/blob/4558b26044ce3ed76719e6fb3461357decb5a0b6/.kube-linter.yaml)).
Every include/omission/customization is recorded inline in `.kube-linter.yaml`.

Notable adaptations:

- Replace built-in `latest-tag` with custom `mutable-tag` whose `BlockList`
  keeps the default untagged/`:latest` patterns and adds `:odh-stable` / `:dev`.
- Add `dangling-service`, `dangling-networkpolicy`,
  `dangling-networkpolicypeer-podselector`, `mismatching-selector` as
  regression nets (silent on the onboarding HEAD).
- Omit HA-oriented checks (`no-rolling-update-strategy`,
  `minimum-three-replicas`, `dnsconfig-options`, …) with re-arm comments —
  controller and operands are deliberate single-replica.

Custom checks: `mutable-tag`, `no-system-group-binding`,
`sa-subject-namespace`, `sa-subject-exists`.

## Exceptions (object annotations)

Checks stay enabled. Day-one green uses narrow `ignore-check.kube-linter.io/*`
annotations with rationale and re-arm notes:

| Profile / object | Check | Why |
| --- | --- | --- |
| `ClusterRoleBinding/ai-gateway-controller-rolebinding` | `access-to-create-pods`, `access-to-secrets` | Expected ExtProc Creates; cluster-wide Secret verbs (agc-cred-* limit is controller-only, not RBAC) |
| `ClusterRoleBinding/ai-gateway-controller-praxis-core-rolebinding` | `access-to-create-pods`, `access-to-secrets` | Embedded praxis core creates per-tenant Proxy Deployments; Secret get/list/watch for Proxy workload material |
| `Deployment/ai-gateway-controller` | `mutable-tag` | `params.env` `:odh-stable` placeholder; digest pin via AIGO/params (follow-up) |
| ExtProc Deployments (`payload-processing`, `payload-pre-processing`) in `external-model` ODH overlay (JSON6902 patches) | `use-namespace`, `mutable-tag` | Runtime PostRender/Rename; vendored mutable ExtProc image tag until vendor-pin follow-up |
| ExtProc Services (`payload-processing`, `payload-pre-processing`, `payload-processing-metrics`) in `external-model` ODH overlay | `use-namespace` | Runtime PostRender/Rename; Services have no image tag |
| `ClusterRoleBinding/payload-processing-metrics-auth` | `sa-subject-exists` | Runtime Rename of ExtProc SA; overlay SA subject uses gateway-namespace placeholder |
| `ClusterRoleBinding/payload-processing-metrics-reader` | `sa-subject-exists` | RHOAI-only default monitoring SA (not in corpus); ODH uses a different monitoring subject |
| consumer-portal Deployment | `use-namespace`, `mutable-tag`, `read-secret-from-env-var` | Render `SetNamespace` / auth-proxy image token; oauth2-proxy env secret contract |
| consumer-portal Service | `use-namespace` | Render `SetNamespace`; Service has no image tag or secret env |

ExtProc suppressions live as patches under
`config/manifests/external-model/overlays/odh/` so `make get-manifests` cannot
wipe them from vendored trees. See
`config/manifests/external-model/overlays/odh/kube-linter-annotations.yaml`
for the class list.

## Coverage limits

Static lint does **not** prove:

- Effective runtime RBAC containment after tenant PostRender / Rename
- That platform identities (e.g. `prometheus-k8s`) exist on a given cluster
- Image digests after operator related-image substitution
- `unset-cpu-requirements` catching missing **limits** when requests are set
  (consumer-portal currently has `requests.cpu` only — check stays silent)
- Full product install / peer integration (L3/L4)

Follow-ups (not blocking this onboarding):

- Digest-pin controller / kube-auth-proxy via AIGO or `params.env`
- Vendor-pin `praxis-extproc` away from `:dev`
- Optional: add `limits.cpu` on consumer-portal (hygiene; outside current check coverage)

## CI

`.github/workflows/kube-linter.yml` discovers profiles from
`make print-lint-profiles` and runs `make lint-manifests/<profile>` with
fail-closed findings, plus a separate `kube-linter fixtures` job for custom
CEL checks. Required branch-protection entries are `kube-linter fixtures` and
the matrix job names `kube-linter (<profile>)` for each profile above (or a
future aggregate summary job).

## Fixture evidence

Recorded against `.kube-linter.yaml` with kube-linter `v0.8.3`:

```text
PASS mutable-tag :dev fires: 1 finding(s) for mutable-tag
PASS mutable-tag :odh-stable fires: 1 finding(s) for mutable-tag
PASS mutable-tag digest silent: mutable-tag silent
PASS no-system-group-binding fires: 1 finding(s) for no-system-group-binding
PASS no-system-group-binding silent: no-system-group-binding silent
PASS sa-subject-namespace fires: 1 finding(s) for sa-subject-namespace
PASS sa-subject-namespace silent: sa-subject-namespace silent
PASS sa-subject-exists cross-ns fires: 1 finding(s) for sa-subject-exists
PASS sa-subject-exists CRB wrong-ns fires: 1 finding(s) for sa-subject-exists
PASS sa-subject-exists empty corpus fires: 1 finding(s) for sa-subject-exists
PASS sa-subject-exists same/explicit-ns silent: sa-subject-exists silent
PASS sa-subject-exists both-ns-absent silent: sa-subject-exists silent
```

Re-run with `make lint-kube-linter-fixtures` after any custom-check edit.
