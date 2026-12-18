# Pull request description examples

These examples adapt two merged PRs to the [PR template](PULL_REQUEST_TEMPLATE.md).

## Bug fix

Adapted from [#304](https://github.com/opendatahub-io/ai-gateway-controller/pull/304).

```markdown
fix(controller): stop repeated status updates for rejected models

## Description

Two rejected ExternalModels in one tenant could trigger endless status
updates. The controller included the gateway name in a model's rejection
when reconciling that model and removed it when reconciling its sibling.
Each write triggered another reconciliation.

For models with `gatewayRefs`, the controller now writes the rejection
only when reconciling that model.

## How Has This Been Tested?

In envtest, one rejected model had 19 distinct resource versions in one
idle second on `main` and one with the fix. The healthy model stayed
published. Both `make test` and `make lint` passed.
```

## Behavior change

Adapted from [#282](https://github.com/opendatahub-io/ai-gateway-controller/pull/282).

```markdown
feat(tenant): keep IPP serving while Praxis starts

## Description

Switching a tenant to Praxis used to delete IPP before Praxis was ready
because both processors used the same resource names. Requests failed
during startup.

When `maas-controller` requests a handover on a `MaasTenantConfig`, Praxis
now starts under temporary names alongside IPP. The gateway switches to
Praxis once it's ready. Tenants without a request keep their current setup.

Merge this before opendatahub-io/models-as-a-service#1970. During the
switch, a tenant runs a second set of ExtProc pods. ExternalModels can
still see a gap while policies catch up. On OpenShift, the default
45-second listener drain can cut off longer streams.

Part of [RHAI-48850](https://redhat.atlassian.net/browse/RHAI-48850)

## How Has This Been Tested?

On a test cluster, all 1,342 short requests succeeded during the switch.
On `main`, 119 failed in 59 seconds. Unit tests and envtest passed.
```
