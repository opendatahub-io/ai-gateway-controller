#!/usr/bin/env bash
# Positive/negative fixture controls for every custom check in
# .kube-linter.yaml. A silent positive control is a control failure.
#
# Usage (from repo root):
#   bash test/kube-linter/custom-checks.sh
#   bash test/kube-linter/custom-checks.sh path/to/.kube-linter.yaml
#
# Requires go; downloads pinned kube-linter on first use.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
fixtures="$(cd "$(dirname "${BASH_SOURCE[0]}")/fixtures" && pwd)"
config="${1:-$root/.kube-linter.yaml}"
version="v0.8.3"

[ -f "$config" ] || { printf 'config not found: %s\n' "$config" >&2; exit 2; }

out='' status=0
run() {
  out="$(env GOFLAGS= GOWORK=off GOTOOLCHAIN=auto go run \
    "golang.stackrox.io/kube-linter/cmd/kube-linter@$version" lint \
    --config "$config" --format plain "$1" 2>&1)" && status=0 || status=$?
}

failures=0
boolean_like_scalars='(y|Y|n|N|yes|Yes|YES|no|No|NO|on|On|ON|off|Off|OFF)'

assert() { # label check-name expected-count fixture
  local label="$1" check="$2" expected="$3" fixture="$4" count
  if grep -Eq ":[[:space:]]*${boolean_like_scalars}([[:space:]]+#.*)?\$" "$fixture"; then
    printf 'FAIL %s: fixture has an unquoted YAML 1.1 boolean-like scalar\n' "$label" >&2
    failures=$((failures + 1))
    return
  fi
  run "$fixture"
  if grep -qF 'no valid objects found' <<<"$out"; then
    printf 'FAIL %s: no valid objects found — fixture decoded to nothing\n' "$label" >&2
    failures=$((failures + 1))
    return
  fi
  # CEL evaluation errors are attributed to the check name in v0.8.3 plain
  # output; counting them as findings would let a broken expression pass a
  # positive control. Match the production runner's operational rejection.
  if grep -qF 'error evaluating CEL check expression:' <<<"$out"; then
    printf 'FAIL %s: CEL evaluation error (not a finding)\n' "$label" >&2
    failures=$((failures + 1))
    return
  fi
  count="$(grep -c "check: ${check}" <<<"$out" || true)"
  if [ "$status" -gt 1 ]; then
    printf 'FAIL %s: kube-linter exited %s (operational failure)\n' "$label" "$status" >&2
    failures=$((failures + 1))
  elif [ "$expected" -gt 0 ]; then
    if [ "$status" -ne 1 ]; then
      printf 'FAIL %s: positive control exited %s, expected 1\n' "$label" "$status" >&2
      failures=$((failures + 1))
    elif [ "$count" -eq "$expected" ]; then
      printf 'PASS %s: %s finding(s) for %s\n' "$label" "$count" "$check"
    else
      printf 'FAIL %s: %s finding(s) for %s, expected %s\n' "$label" "$count" "$check" "$expected" >&2
      failures=$((failures + 1))
    fi
  elif [ "$count" -eq 0 ]; then
    # Negative: the named check must be silent. Other checks may still fire
    # (exit 1); that is not a failure of this control.
    printf 'PASS %s: %s silent\n' "$label" "$check"
  else
    printf 'FAIL %s: negative control saw %s finding(s) for %s\n' "$label" "$count" "$check" >&2
    failures=$((failures + 1))
  fi
}

assert 'mutable-tag :dev fires' mutable-tag 1 "$fixtures/mutable-tag-positive.yaml"
assert 'mutable-tag :odh-stable fires' mutable-tag 1 "$fixtures/mutable-tag-odh-stable-positive.yaml"
assert 'mutable-tag digest silent' mutable-tag 0 "$fixtures/mutable-tag-negative.yaml"
assert 'no-system-group-binding fires' no-system-group-binding 1 "$fixtures/no-system-group-binding-positive.yaml"
assert 'no-system-group-binding silent' no-system-group-binding 0 "$fixtures/no-system-group-binding-negative.yaml"
assert 'sa-subject-namespace fires' sa-subject-namespace 1 "$fixtures/sa-subject-namespace-positive.yaml"
assert 'sa-subject-namespace silent' sa-subject-namespace 0 "$fixtures/sa-subject-namespace-negative.yaml"
assert 'sa-subject-exists cross-ns fires' sa-subject-exists 1 "$fixtures/sa-subject-exists-positive.yaml"
assert 'sa-subject-exists CRB wrong-ns fires' sa-subject-exists 1 "$fixtures/sa-subject-exists-clusterrolebinding-positive.yaml"
assert 'sa-subject-exists empty corpus fires' sa-subject-exists 1 "$fixtures/sa-subject-exists-empty-corpus-positive.yaml"
assert 'sa-subject-exists same/explicit-ns silent' sa-subject-exists 0 "$fixtures/sa-subject-exists-negative.yaml"
assert 'sa-subject-exists both-ns-absent silent' sa-subject-exists 0 "$fixtures/sa-subject-exists-both-ns-absent-negative.yaml"

exit "$failures"
