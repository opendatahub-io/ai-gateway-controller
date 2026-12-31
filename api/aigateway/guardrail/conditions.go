/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package guardrail

// Condition types published on AIGuardrail.status, per the guardrails
// proposal (models-as-a-service .../guardrails-responses/
// 02-guardrails-low-level-details.md).
//
// These are exported so the per-tenant catalog compiler can gate on them by
// symbol instead of re-declaring the strings. A consumer must treat a
// condition as authoritative only when its ObservedGeneration equals the
// AIGuardrail's metadata.generation: a True verdict left over from an earlier
// generation says nothing about the current spec, so a plain
// apimeta.IsStatusConditionTrue check would admit a stale acceptance.
const (
	ConditionAccepted      = "Accepted"
	ConditionResolvedRefs  = "ResolvedRefs"
	ConditionProviderReady = "ProviderReady"
	ConditionCompatible    = "Compatible"
)
