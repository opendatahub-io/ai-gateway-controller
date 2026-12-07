# Manifest lint profile registry for kube-linter.
#
# Include from the root Makefile (GNU Make):
#
#     include hack/lint-manifests.mk
#
# One explicit target per deployment context calls the generic engine
# (hack/lint-manifests.sh), which lints exactly one profile per
# invocation and never changes when profiles change. Targets are
# enumerated — not a pattern rule — so a mistyped profile name fails
# with "No rule to make target" instead of linting nothing.
#
# Renderer: pinned standalone Kustomize v5.8.1 (repo has no v5 CLI pin;
# go.mod only vendors kustomize/api). --enable-helm is required by the
# Kustomize recipe; none of these roots declare helmCharts.
#
# Findings fail by default (KUBE_LINTER_FAIL_ON_FINDINGS=true). No
# per-profile advisory overrides — day-one is fail-closed.

# Profile names are lowercase alphanumeric segments with hyphens or
# underscores, optionally slash-separated (overlays/prod): CI validates
# this shape before using a profile name, so a name outside it fails
# the workflow instead of linting.
LINT_PROFILES := \
	controller-self-default \
	external-model-odh \
	consumer-portal-base \
	consumer-portal-openshift

.PHONY: lint-manifests print-lint-profiles $(addprefix lint-manifests/,$(LINT_PROFILES))

# Controller bundle deployed by ai-gateway-operator (SourcePath: default)
# from vendored config/self. Standalone: make install.
lint-manifests/controller-self-default:
	bash ./hack/lint-manifests.sh controller-self-default \
	  config/self/default/kustomization.yaml \
	  sigs.k8s.io/kustomize/kustomize/v5@v5.8.1 build --enable-helm \
	  config/self/default

# Controller-owned ExtProc dataplane entrypoint (--manifest-path default).
# Composes vendored praxis-extproc/overlays/odh; do not lint that base alone.
lint-manifests/external-model-odh:
	bash ./hack/lint-manifests.sh external-model-odh \
	  config/manifests/external-model/overlays/odh/kustomization.yaml \
	  sigs.k8s.io/kustomize/kustomize/v5@v5.8.1 build --enable-helm \
	  config/manifests/external-model/overlays/odh

# Consumer portal OIDC auth-proxy (--consumer-portal-manifest-path default).
lint-manifests/consumer-portal-base:
	bash ./hack/lint-manifests.sh consumer-portal-base \
	  config/manifests/consumer-portal/base/kustomization.yaml \
	  sigs.k8s.io/kustomize/kustomize/v5@v5.8.1 build --enable-helm \
	  config/manifests/consumer-portal/base

# Consumer portal OpenShift sign-in mode.
lint-manifests/consumer-portal-openshift:
	bash ./hack/lint-manifests.sh consumer-portal-openshift \
	  config/manifests/consumer-portal/openshift/kustomization.yaml \
	  sigs.k8s.io/kustomize/kustomize/v5@v5.8.1 build --enable-helm \
	  config/manifests/consumer-portal/openshift

lint-manifests: ## Lint every manifest profile (all run; fails afterwards)
	@failed=0; for profile in $(LINT_PROFILES); do \
	  $(MAKE) --no-print-directory lint-manifests/$$profile || failed=1; done; exit $$failed

# CI discovers its matrix from this target: the workflow converts the
# output to a JSON matrix object. The contract — one plain profile per
# line, nothing else — is load-bearing.
print-lint-profiles: ## Print the lint profile list, one per line
	@printf '%s\n' $(LINT_PROFILES)

.PHONY: lint-kube-linter-fixtures
lint-kube-linter-fixtures: ## Positive/negative fixtures for custom kube-linter checks
	bash ./test/kube-linter/custom-checks.sh
