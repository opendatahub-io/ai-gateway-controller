# Embedding Praxis core in ai-gateway-controller

Spike notes for running `gateway-controller`'s Praxis core layer inside this
controller's manager, instead of deploying a standalone gateway-controller
binary. Upstream contract:
[`PRAXIS_CORE_IMPORT.md`](https://github.com/praxis-proxy/gateway-controller/blob/main/docs/PRAXIS_CORE_IMPORT.md).

## What is embedded

| Included | Excluded |
| --- | --- |
| `praxis.io` `Proxy` + `Policy` APIs | `aigateway.praxis.io` Tenant / AIGateway facade |
| `pkg/controller/praxis` via `AddToScheme` + `AddToManager` | Wiring Proxies to models / routes (later) |
| Per-tenant `Proxy` (`tenant-praxis[-<id>]` in Gateway namespace / `status.gatewayRef.namespace`; `static_response` until wiring) | Install-time image plumbing (digest hard-coded for now) |

Pin (pseudo-version in `go.mod`):

```text
github.com/praxis-proxy/gateway-controller v0.0.0-20261214124137-7df5c68b674e
```

Commit: `7df5c68b674e036b2b995c8ac2fc626ec545b39c` (`main` tip when pinned).

## Opt-in flag

`--enable-praxis-proxy` (default **false**) gates everything this spike adds
at runtime:

| When off (default) | When on |
| --- | --- |
| No `praxiscore.AddToScheme` / `AddToManager` | Scheme + Proxy/Policy reconcilers registered |
| Portal-only Deployment cache selector | Deployment selector also admits `managed-by=gateway-controller` children; Secret/SA transforms + `DisableFor` as below |
| Tenant reconciler skips Proxy ensure/delete | Per-tenant `Proxy` in the Gateway namespace |

CRDs and RBAC still ship in the install bundle so turning the flag on does
not require a separate CRD install. Existing clusters keep prior behavior
until the flag is set (AIGO / Deployment args).

## Install wiring

- CRDs: `config/self/crd/bases/praxis.io_{proxies,policies}.yaml` (from
  `make manifests`)
- RBAC: `config/self/rbac/praxis-core/` — generated ClusterRole plus a
  binding to the `ai-gateway-controller` ServiceAccount (kept separate from
  the hand-written `clusterrole.yaml`)
- Manager: `cmd/manager/main.go` registers praxis core after the existing
  reconcilers **only when `--enable-praxis-proxy` is set**

**Do not** install a standalone `gateway-controller` in the same cluster
while the flag is on: two managers reconciling the same `Proxy` objects will
fight.

## Cache defaults (spike, flag on)

Upstream `CacheOptions()` + `ClientOptions()` must be taken **both or
neither**. This manager already scopes consumer-portal informers and enables
unstructured client caching, so the spike does **not** adopt those helpers
wholesale.

With the flag on, `managerCacheByObject(true)`:

1. Keeps consumer-portal **Pod** label scoping (`app.kubernetes.io/name`)
2. Scopes **Deployment** to
   `app.kubernetes.io/managed-by in (ai-gateway-controller, gateway-controller)`
   so portal auth-proxy and praxis Proxy children stay visible without caching
   every Deployment in the cluster; keeps `TransformStripManagedFields`
3. Installs Secret annotation/managedFields stripping and ServiceAccount
   managedFields stripping for the cluster-wide metadata watches praxis
   registers

With the flag off, Deployments stay portal-only (`CacheByObject()` as before).
