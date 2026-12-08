#!/usr/bin/env bash
# Konflux PR build simulator for opendatahub-io/ai-gateway-controller (RHAI-138576).
#
# Simulates the ODH PR PipelineRun:
#   .tekton/odh-ai-gateway-controller-pull-request.yaml
#   dockerfile=Dockerfile, path-context=., output quay.io/opendatahub/odh-ai-gateway-controller
#
# Modes:
#   static | hermetic | image | operator-smoke | builder-go | target | all
#
# Environment (common):
#   IMAGE                 Local tag for the controller image
#   CONTAINER_TOOL        docker or podman (default docker)
#   PLATFORM              Build platform (default linux/amd64)
#   OPERATOR_REPO         ai-gateway-operator git URL
#   OPERATOR_REF          Full commit SHA to pin
#   OPERATOR_IMAGE        Local tag for the pinned operator image
#   CLUSTER_NAME          Kind cluster name
#   OPERATOR_NAMESPACE    Namespace for operator + workloads (default ai-gateway-system)
set -euo pipefail

MODE="${1:-all}"
REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

IMAGE="${IMAGE:-quay.io/opendatahub/odh-ai-gateway-controller:pr-validation}"
CONTAINER_TOOL="${CONTAINER_TOOL:-docker}"
# Default to the host arch so local CGO builds on arm64 Macs are not forced
# through linux/amd64 (gcc -m64). CI sets PLATFORM=linux/amd64 explicitly.
if [ -z "${PLATFORM:-}" ]; then
  case "$(uname -m)" in
    arm64|aarch64) PLATFORM=linux/arm64 ;;
    *) PLATFORM=linux/amd64 ;;
  esac
fi
OPERATOR_REPO="${OPERATOR_REPO:-https://github.com/opendatahub-io/ai-gateway-operator.git}"
# Pin deliberately: bump when Kind smoke needs a newer AIGO contract.
OPERATOR_REF="${OPERATOR_REF:-09263d623043a5557bcf308326029bfa53f0b793}"
OPERATOR_IMAGE="${OPERATOR_IMAGE:-quay.io/opendatahub/odh-ai-gateway-operator:pr-validation-pin}"
CLUSTER_NAME="${CLUSTER_NAME:-aigc-pr-validation}"
OPERATOR_NAMESPACE="${OPERATOR_NAMESPACE:-ai-gateway-system}"
RELATED_IMAGE_ENV="${RELATED_IMAGE_ENV:-RELATED_IMAGE_ODH_AI_GATEWAY_CONTROLLER_IMAGE}"

info() { printf 'ℹ️  %s\n' "$*"; }
pass() { printf '✅ %s\n' "$*"; }
err()  { printf '❌ %s\n' "$*" >&2; }

require_cmd() {
  if ! command -v "$1" >/dev/null 2>&1; then
    err "required command not found: $1"
    exit 1
  fi
}

# resolve_konflux_target reads dockerfile/path-context from the PR PipelineRun.
resolve_konflux_target() {
  local pr_file=".tekton/odh-ai-gateway-controller-pull-request.yaml"
  [ -f "$pr_file" ] || { err "missing $pr_file"; exit 1; }
  require_cmd awk
  KONFLUX_DOCKERFILE="$(awk '
    $1 == "-" && $2 == "name:" && $3 == "dockerfile" { want=1; next }
    want && $1 == "value:" { print $2; exit }
  ' "$pr_file" | tr -d '"')"
  KONFLUX_PATH_CONTEXT="$(awk '
    $1 == "-" && $2 == "name:" && $3 == "path-context" { want=1; next }
    want && $1 == "value:" { print $2; exit }
  ' "$pr_file" | tr -d '"')"
  [ -n "$KONFLUX_DOCKERFILE" ] || KONFLUX_DOCKERFILE=Dockerfile
  [ -n "$KONFLUX_PATH_CONTEXT" ] || KONFLUX_PATH_CONTEXT=.
  CONTAINERFILE="$KONFLUX_DOCKERFILE"
  BUILD_CONTEXT="$KONFLUX_PATH_CONTEXT"
}

# builder_go_version reads the go-toolset tag from the Konflux Dockerfile.
builder_go_version() {
  resolve_konflux_target
  local df="$CONTAINERFILE" version
  [ -f "$df" ] || { err "dockerfile not found: $df"; exit 1; }
  # Prefer an explicit go-toolset:X.Y tag; fall back to ARG GOLANG_VERSION (ODH Dockerfile).
  version="$(
    sed -nE 's/.*go-toolset:([0-9]+(\.[0-9]+)*).*/\1/p' "$df" | head -1
  )"
  if [ -z "$version" ]; then
    version="$(awk -F= '/^ARG[[:space:]]+GOLANG_VERSION=/ { print $2; exit }' "$df")"
  fi
  [ -n "$version" ] || { err "could not resolve go-toolset / GOLANG_VERSION from $df"; exit 1; }
  printf '%s\n' "$version"
}

validate_static() {
  info "Static validation of Konflux build inputs..."
  resolve_konflux_target
  require_cmd grep

  [ -f "$CONTAINERFILE" ] || { err "missing dockerfile $CONTAINERFILE"; exit 1; }
  [ -f go.mod ] || { err "missing go.mod"; exit 1; }
  if grep -Eq '^[[:space:]]*require([[:space:](]|$)' go.mod; then
    [ -s go.sum ] || { err "go.mod declares dependencies but go.sum is missing or empty"; exit 1; }
    pass "go.mod/go.sum present"
  fi

  # Every COPY source the Dockerfile stages must exist in the checkout.
  local line src missing=0
  while IFS= read -r line; do
    case "$line" in
      COPY\ --from=*) continue ;;
    esac
    # shellcheck disable=SC2086
    set -- $line
    shift # COPY
    while [ $# -gt 1 ]; do
      src="$1"
      shift
      case "$src" in
        --*) continue ;;
      esac
      if [ ! -e "$src" ]; then
        err "Dockerfile COPY source missing: $src"
        missing=1
      fi
    done
  done < <(grep -E '^COPY[[:space:]]' "$CONTAINERFILE" || true)
  [ "$missing" -eq 0 ] || exit 1
  pass "Dockerfile COPY sources exist"

  # Binary defaults must match trees the image stages.
  local -a required_paths=(
    config/manifests/external-model/overlays/odh
    config/manifests/consumer-portal/base
    config/manifests/consumer-portal/openshift
    config/manifests/praxis-extproc
  )
  local p
  for p in "${required_paths[@]}"; do
    [ -e "$p" ] || { err "manifest path contract broken: missing $p"; exit 1; }
  done
  pass "manifest path contract (binary defaults) present"

  # GOEXPERIMENT=strictfipsruntime is a UBI go-toolset feature; document, do not soft-fail.
  if grep -q 'GOEXPERIMENT=strictfipsruntime\|strictfipsruntime' "$CONTAINERFILE"; then
    pass "Dockerfile requests strictfipsruntime (stock GHA Go cannot simulate; image build covers UBI)"
  fi
}

# hermetic_go_preflight proves go.sum is complete enough for an offline build of
# the shipped package. Matches instructions.md Step 2.1b.
hermetic_go_preflight() (
  local workdir modcache toolchain
  require_cmd go
  workdir="$(mktemp -d)"
  trap 'chmod -R u+w "$workdir" 2>/dev/null || true; rm -rf "$workdir"' EXIT
  modcache="$workdir/gomodcache"
  toolchain="${GOTOOLCHAIN:-local}"

  # Compare contents, not git status: a dirty but legitimate local go.mod/go.sum
  # must still pass when preflight does not rewrite either file.
  cp -a go.mod go.sum "$workdir/"
  snapshot_ok() {
    cmp -s "$workdir/go.mod" go.mod && cmp -s "$workdir/go.sum" go.sum
  }

  info "Warming module cache from a copy (so download cannot repair the checkout go.sum)..."
  cp -a . "$workdir/src"
  ( cd "$workdir/src" && GOTOOLCHAIN="$toolchain" GOMODCACHE="$modcache" go mod download )

  info "Offline build of ./cmd/manager with GOPROXY=off..."
  # Stock setup-go cannot provide GOEXPERIMENT=strictfipsruntime. Match the
  # package target and GOOS; leave CGO off so the preflight is hermetic without
  # UBI CGO deps. The container image build still exercises CGO on UBI.
  GOTOOLCHAIN="$toolchain" GOMODCACHE="$modcache" GOPROXY=off GOFLAGS="-mod=readonly" \
    CGO_ENABLED=0 GOOS=linux go build -buildvcs=false -o "$workdir/manager" ./cmd/manager

  snapshot_ok || {
    err "go.mod/go.sum mutated by preflight"
    diff -u "$workdir/go.mod" go.mod >&2 || true
    diff -u "$workdir/go.sum" go.sum >&2 || true
    exit 1
  }
  pass "./cmd/manager builds with GOPROXY=off"
)

validate_hermetic() {
  validate_static
  hermetic_go_preflight
}

validate_image() {
  resolve_konflux_target
  require_cmd "$CONTAINER_TOOL"
  validate_static

  info "Building $IMAGE from $CONTAINERFILE (context $BUILD_CONTEXT)..."
  "$CONTAINER_TOOL" build \
    --platform="$PLATFORM" \
    -f "$CONTAINERFILE" \
    -t "$IMAGE" \
    "$BUILD_CONTEXT"
  pass "image build succeeded"

  local cid
  cid="$("$CONTAINER_TOOL" create --platform="$PLATFORM" "$IMAGE")"
  trap '"$CONTAINER_TOOL" rm -f "$cid" >/dev/null 2>&1 || true' RETURN

  local p
  for p in \
    /config/manifests/praxis-extproc \
    /config/manifests/external-model \
    /config/manifests/consumer-portal
  do
    if ! "$CONTAINER_TOOL" cp "$cid:$p" /tmp/aigc-manifest-check >/dev/null 2>&1; then
      err "image missing staged path $p"
      exit 1
    fi
    rm -rf /tmp/aigc-manifest-check
  done
  pass "image contains /config/manifests/{praxis-extproc,external-model,consumer-portal}"

  # USER 1001 + ENTRYPOINT /manager — prove the binary starts far enough to
  # reject empty cluster config rather than missing staged manifests.
  info "Smoke-running the image as non-root (expect kubeconfig failure, not missing manifests)..."
  set +e
  local out
  out="$("$CONTAINER_TOOL" run --rm --user 1001 --platform="$PLATFORM" "$IMAGE" 2>&1)"
  local rc=$?
  set -e
  if printf '%s' "$out" | grep -qiE 'no such file|manifest-path|stat /config/manifests'; then
    err "controller failed on staged manifests:"
    printf '%s\n' "$out" >&2
    exit 1
  fi
  # Docker/podman client failures (125) and exec failures (126/127) must not
  # count as a successful "controller started" signal.
  case "$rc" in
    125|126|127)
      err "container runtime failed before controller kubeconfig check (exit $rc):"
      printf '%s\n' "$out" >&2
      exit 1
      ;;
  esac
  if [ "$rc" -eq 0 ]; then
    err "controller exited 0 unexpectedly without a cluster"
    exit 1
  fi
  if ! printf '%s' "$out" | grep -qiE 'kubeconfig|no configuration has been provided|unable to load in-cluster'; then
    err "expected kubeconfig/in-cluster config failure, got exit $rc:"
    printf '%s\n' "$out" >&2
    exit 1
  fi
  pass "non-root entrypoint runs (exit $rc; kubeconfig failure as expected)"
}

wait_crd_established() {
  local name="$1" i
  for i in $(seq 1 60); do
    if kubectl --context "kind-${CLUSTER_NAME}" get crd "$name" \
      -o jsonpath='{.status.conditions[?(@.type=="Established")].status}' 2>/dev/null | grep -qx True; then
      return 0
    fi
    sleep 2
  done
  err "CRD $name not Established"
  return 1
}

create_tls_secret() {
  local ns="$1" secret="$2" svc="$3" tmp
  if kubectl --context "kind-${CLUSTER_NAME}" -n "$ns" get secret "$secret" >/dev/null 2>&1; then
    return 0
  fi
  tmp="$(mktemp -d)"
  openssl req -x509 -newkey rsa:2048 -nodes \
    -keyout "$tmp/tls.key" -out "$tmp/tls.crt" -days 1 \
    -subj "/CN=${svc}.${ns}.svc" \
    -addext "subjectAltName=DNS:${svc}.${ns}.svc,DNS:${svc}.${ns}.svc.cluster.local" \
    >/dev/null 2>&1
  kubectl --context "kind-${CLUSTER_NAME}" -n "$ns" create secret tls "$secret" \
    --cert="$tmp/tls.crt" --key="$tmp/tls.key"
  rm -rf "$tmp"
}

dump_operator_diagnostics() {
  local ctx="kind-${CLUSTER_NAME}"
  echo "::group::Kind diagnostics"
  kubectl --context "$ctx" get aigateway default-aigateway -o yaml 2>/dev/null || true
  kubectl --context "$ctx" -n "$OPERATOR_NAMESPACE" get deploy,pods -o wide 2>/dev/null || true
  kubectl --context "$ctx" -n "$OPERATOR_NAMESPACE" describe deploy/ai-gateway-controller 2>/dev/null || true
  kubectl --context "$ctx" -n "$OPERATOR_NAMESPACE" logs deploy/ai-gateway-operator --all-containers --tail=200 2>/dev/null || true
  kubectl --context "$ctx" -n "$OPERATOR_NAMESPACE" logs deploy/ai-gateway-controller --all-containers --tail=200 2>/dev/null || true
  kubectl --context "$ctx" -n "$OPERATOR_NAMESPACE" get events --sort-by=.lastTimestamp 2>/dev/null | tail -40 || true
  echo "::endgroup::"
}

# Subshell so EXIT traps cannot see stale function-locals (LEARNINGS.md).
validate_operator_smoke() (
  resolve_konflux_target
  require_cmd kind
  require_cmd kubectl
  require_cmd git
  require_cmd openssl
  require_cmd "$CONTAINER_TOOL"
  if ! command -v kustomize >/dev/null 2>&1; then
    err "kustomize is required for operator Kind smoke (install or put on PATH)"
    exit 1
  fi

  if ! "$CONTAINER_TOOL" image inspect "$IMAGE" >/dev/null 2>&1; then
    info "Controller image $IMAGE not present locally; building first..."
    validate_image
  fi

  local opdir ctx tmpcfg
  opdir="$(mktemp -d)"
  trap 'rm -rf "$opdir"; kind delete cluster --name "$CLUSTER_NAME" >/dev/null 2>&1 || true' EXIT

  info "Cloning ai-gateway-operator @ ${OPERATOR_REF}..."
  git clone --filter=blob:none --no-checkout "$OPERATOR_REPO" "$opdir/aigo"
  git -C "$opdir/aigo" fetch --depth 1 origin "$OPERATOR_REF"
  git -C "$opdir/aigo" checkout --force "$OPERATOR_REF"

  info "Building pinned operator image $OPERATOR_IMAGE..."
  "$CONTAINER_TOOL" build --platform="$PLATFORM" -f "$opdir/aigo/Dockerfile" \
    -t "$OPERATOR_IMAGE" "$opdir/aigo"
  pass "operator image built from $OPERATOR_REF"

  info "Creating Kind cluster $CLUSTER_NAME..."
  kind delete cluster --name "$CLUSTER_NAME" >/dev/null 2>&1 || true
  kind create cluster --name "$CLUSTER_NAME" --wait 120s
  ctx="kind-${CLUSTER_NAME}"

  kind load docker-image "$IMAGE" --name "$CLUSTER_NAME"
  kind load docker-image "$OPERATOR_IMAGE" --name "$CLUSTER_NAME"
  pass "loaded controller + operator images into Kind"

  # Avoid `make deploy`: resolve-image-ref.sh defaults CONTAINER_TOOL=podman and
  # can leave the Deployment on controller:latest when digest lookup fails.
  info "Deploying pinned ai-gateway-operator via kustomize..."
  tmpcfg="$(mktemp -d)"
  trap 'rm -rf "$opdir" "$tmpcfg"; kind delete cluster --name "$CLUSTER_NAME" >/dev/null 2>&1 || true' EXIT
  cp -a "$opdir/aigo/config" "$tmpcfg/config"
  (
    cd "$tmpcfg/config/manager"
    kustomize edit set image "controller=${OPERATOR_IMAGE}"
  )
  # Pinned AIGO hardcodes namespace: ai-gateway-system. Align the copy with
  # OPERATOR_NAMESPACE so later kubectl -n patches hit the same place.
  (
    cd "$tmpcfg/config/default"
    kustomize edit set namespace "$OPERATOR_NAMESPACE"
  )
  # namePrefix still yields Namespace/ai-gateway-system; rewrite that object's
  # metadata.name to OPERATOR_NAMESPACE without renaming Deployments (prefix kept).
  local rendered="$tmpcfg/rendered.yaml"
  kustomize build "$tmpcfg/config/default" \
    | awk -v ns="$OPERATOR_NAMESPACE" '
        BEGIN { kind=""; inmeta=0; replaced=0 }
        /^---/ {
          if (kind == "Namespace" && replaced == 0) { exit 1 }
          kind=""; inmeta=0; replaced=0; print; next
        }
        /^kind:[[:space:]]*/ { kind=$2 }
        /^metadata:/ { inmeta=1; print; next }
        inmeta && /^  name:/ {
          if (kind == "Namespace") { print "  name: " ns; replaced=1; inmeta=0; next }
        }
        inmeta && /^[^[:space:]]/ { inmeta=0 }
        { print }
        END { if (kind == "Namespace" && replaced == 0) exit 1 }
      ' > "$rendered" || {
        err "failed to apply OPERATOR_NAMESPACE=$OPERATOR_NAMESPACE to rendered Namespace"
        exit 1
      }
  kubectl --context "$ctx" apply -f "$rendered"
  # Single mutate before the first Ready wait: local Kind tags + RELATED_IMAGE for
  # ApplyParams. A second rollout that only changes env is easy to assert wrongly.
  kubectl --context "$ctx" -n "$OPERATOR_NAMESPACE" patch deploy/ai-gateway-operator \
    --type=json -p='[
      {"op":"replace","path":"/spec/template/spec/containers/0/image","value":"'"${OPERATOR_IMAGE}"'"},
      {"op":"replace","path":"/spec/template/spec/containers/0/imagePullPolicy","value":"Never"},
      {"op":"replace","path":"/spec/template/spec/initContainers/0/image","value":"'"${OPERATOR_IMAGE}"'"},
      {"op":"replace","path":"/spec/template/spec/initContainers/0/imagePullPolicy","value":"Never"}
    ]'
  # FAULT_RELATED_IMAGE is only for negative tests; production runs leave it unset.
  local related_for_operator="$IMAGE"
  if [ -n "${FAULT_RELATED_IMAGE:-}" ]; then
    related_for_operator="$FAULT_RELATED_IMAGE"
    info "FAULT_RELATED_IMAGE set — operator will reconcile $related_for_operator"
  fi
  kubectl --context "$ctx" -n "$OPERATOR_NAMESPACE" set env \
    deploy/ai-gateway-operator "${RELATED_IMAGE_ENV}=${related_for_operator}"
  if ! kubectl --context "$ctx" -n "$OPERATOR_NAMESPACE" \
    rollout status deploy/ai-gateway-operator --timeout=180s; then
    dump_operator_diagnostics
    exit 1
  fi
  local related_value=""
  related_value="$(kubectl --context "$ctx" -n "$OPERATOR_NAMESPACE" get deploy/ai-gateway-operator \
    -o jsonpath="{.spec.template.spec.containers[0].env[?(@.name==\"${RELATED_IMAGE_ENV}\")].value}")"
  if [ "$related_value" != "$related_for_operator" ]; then
    err "${RELATED_IMAGE_ENV} on operator is '$related_value', expected '$related_for_operator'"
    dump_operator_diagnostics
    exit 1
  fi
  pass "operator rolled out with ${RELATED_IMAGE_ENV}=$related_for_operator"
  info "Installing Kind prerequisites (stub CRDs + TLS secrets)..."
  kubectl --context "$ctx" apply -f "$REPO_ROOT/manifests/pr-testing/stubs/kind-prereq-crds.yaml"
  local crd
  for crd in \
    podmonitors.monitoring.coreos.com \
    servicemonitors.monitoring.coreos.com \
    prometheusrules.monitoring.coreos.com \
    authpolicies.kuadrant.io \
    tokenratelimitpolicies.kuadrant.io \
    llminferenceservices.serving.kserve.io \
    aiguardrails.aigateway.opendatahub.io \
    httproutes.gateway.networking.k8s.io \
    gateways.gateway.networking.k8s.io
  do
    wait_crd_established "$crd"
  done
  create_tls_secret "$OPERATOR_NAMESPACE" maas-controller-webhook-cert maas-controller-webhook-service
  create_tls_secret "$OPERATOR_NAMESPACE" maas-controller-metrics-tls maas-controller-metrics
  create_tls_secret "$OPERATOR_NAMESPACE" ai-gateway-controller-metrics-tls ai-gateway-controller-metrics
  pass "Kind prerequisites ready"

  info "Applying AIGateway (modelsAsAService=Managed)..."
  kubectl --context "$ctx" apply -f "$REPO_ROOT/manifests/pr-testing/aigateway-maas.yaml"

  # Reconcile evidence: Deployment appears, image equals PR tag, ownerRef present.
  # Do not require Ready — vanilla Kind cannot make OpenShift-oriented probes green.
  local rendered="" i
  for i in $(seq 1 60); do
    if kubectl --context "$ctx" -n "$OPERATOR_NAMESPACE" get deploy/ai-gateway-controller >/dev/null 2>&1; then
      rendered="$(kubectl --context "$ctx" -n "$OPERATOR_NAMESPACE" get deploy/ai-gateway-controller \
        -o jsonpath='{.spec.template.spec.containers[0].image}')"
      if [ -n "$rendered" ]; then
        break
      fi
    fi
    echo "waiting for ai-gateway-controller Deployment... ($i/60)"
    sleep 5
  done
  if [ -z "$rendered" ]; then
    err "ai-gateway-controller Deployment never appeared"
    dump_operator_diagnostics
    exit 1
  fi
  if [ "$rendered" != "$IMAGE" ]; then
    err "rendered image '$rendered' != PR image '$IMAGE'"
    dump_operator_diagnostics
    exit 1
  fi
  pass "Deployment image wiring: $rendered"

  local owner=""
  owner="$(kubectl --context "$ctx" -n "$OPERATOR_NAMESPACE" get deploy/ai-gateway-controller \
    -o jsonpath='{.metadata.ownerReferences[?(@.kind=="AIGateway")].name}')"
  if [ "$owner" != "default-aigateway" ]; then
    err "expected ownerReference AIGateway/default-aigateway, got '$owner'"
    dump_operator_diagnostics
    exit 1
  fi
  pass "reconcile evidence: ownerReference AIGateway/default-aigateway"

  # observedGeneration catching up proves the operator wrote status after apply.
  local gen="" obs="" reconciled=false
  for i in $(seq 1 36); do
    gen="$(kubectl --context "$ctx" get aigateway default-aigateway -o jsonpath='{.metadata.generation}' 2>/dev/null || true)"
    obs="$(kubectl --context "$ctx" get aigateway default-aigateway -o jsonpath='{.status.observedGeneration}' 2>/dev/null || true)"
    if [ -n "$gen" ] && [ -n "$obs" ] && [ "$gen" = "$obs" ]; then
      reconciled=true
      break
    fi
    # Some module versions only expose Ready-style conditions; treat DeploymentsAvailable True as evidence.
    if kubectl --context "$ctx" get aigateway default-aigateway \
      -o jsonpath='{.status.conditions[?(@.type=="DeploymentsAvailable")].status}' 2>/dev/null | grep -Eq 'True|False'; then
      reconciled=true
      break
    fi
    echo "waiting for AIGateway reconcile evidence... ($i/36) gen=$gen obs=$obs"
    sleep 5
  done
  if [ "$reconciled" != "true" ]; then
    err "no AIGateway reconcile evidence after wait (gen=$gen obs=$obs)"
    dump_operator_diagnostics
    exit 1
  fi
  pass "reconcile evidence on AIGateway (observedGeneration or DeploymentsAvailable)"

  # Operator itself must not be crash-looping while we assert.
  local op_restarts=""
  if ! op_restarts="$(kubectl --context "$ctx" -n "$OPERATOR_NAMESPACE" get pods \
    -l app.kubernetes.io/name=ai-gateway-operator \
    -o jsonpath='{.items[0].status.containerStatuses[0].restartCount}')"; then
    err "failed to read ai-gateway-operator restartCount"
    dump_operator_diagnostics
    exit 1
  fi
  if [ -z "$op_restarts" ]; then
    err "ai-gateway-operator restartCount missing (no matching pod/containerStatuses?)"
    dump_operator_diagnostics
    exit 1
  fi
  if [ "$op_restarts" != "0" ]; then
    err "ai-gateway-operator restarted ${op_restarts} time(s)"
    dump_operator_diagnostics
    exit 1
  fi
  pass "ai-gateway-operator restartCount=0"
)

case "$MODE" in
  static)          validate_static ;;
  hermetic)        validate_hermetic ;;
  image)           validate_image ;;
  operator-smoke)  validate_operator_smoke ;;
  builder-go)      builder_go_version ;;
  target)
    resolve_konflux_target
    printf 'dockerfile=%s\ncontext=%s\nbuilder_go=%s\n' \
      "$CONTAINERFILE" "$BUILD_CONTEXT" "$(builder_go_version)"
    ;;
  all)
    validate_hermetic
    validate_image
    validate_operator_smoke
    ;;
  *)
    err "Unknown mode: $MODE"
    echo "Usage: $0 <static|hermetic|image|operator-smoke|builder-go|target|all>" >&2
    exit 2
    ;;
esac
