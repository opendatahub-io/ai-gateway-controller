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

import (
	guardrailapi "github.com/opendatahub-io/ai-gateway-controller/api/aigateway/guardrail"
)

// Aliases for consumers that import the attachment contract from this package.
// It moved to the api module, which does not depend on controller-runtime.

// Condition types published on AIGuardrail.status.
//
// Deprecated: use the constants in api/aigateway/guardrail.
const (
	ConditionAccepted      = guardrailapi.ConditionAccepted
	ConditionResolvedRefs  = guardrailapi.ConditionResolvedRefs
	ConditionProviderReady = guardrailapi.ConditionProviderReady
	ConditionCompatible    = guardrailapi.ConditionCompatible
)

// Attachment resolution errors.
//
// Deprecated: use the errors in api/aigateway/guardrail.
var (
	ErrPolicyNotFound     = guardrailapi.ErrPolicyNotFound
	ErrReadFailure        = guardrailapi.ErrReadFailure
	ErrNotAccepted        = guardrailapi.ErrNotAccepted
	ErrStaleGeneration    = guardrailapi.ErrStaleGeneration
	ErrBindingUnavailable = guardrailapi.ErrBindingUnavailable
	ErrUnknownCheck       = guardrailapi.ErrUnknownCheck
	ErrDuplicateCheck     = guardrailapi.ErrDuplicateCheck
)

// Attachment resolution types.
//
// Deprecated: use the types in api/aigateway/guardrail.
type (
	Attachment         = guardrailapi.Attachment
	AttachmentResolver = guardrailapi.AttachmentResolver
	Check              = guardrailapi.Check
	Policy             = guardrailapi.Policy
	PolicyCondition    = guardrailapi.PolicyCondition
	PolicyReader       = guardrailapi.PolicyReader
	ResolvedPolicy     = guardrailapi.ResolvedPolicy
)

// NewAttachmentResolver returns an AttachmentResolver backed by reader.
//
// Deprecated: use NewAttachmentResolver in api/aigateway/guardrail.
func NewAttachmentResolver(reader PolicyReader) *AttachmentResolver {
	return guardrailapi.NewAttachmentResolver(reader)
}

// CheckID returns the stable identity for an AIGuardrail check.
//
// Deprecated: use CheckID in api/aigateway/guardrail.
func CheckID(namespace, guardrailName, checkName string) string {
	return guardrailapi.CheckID(namespace, guardrailName, checkName)
}

// CheckHeaderName returns the request header name for an AIGuardrail check.
//
// Deprecated: use CheckHeaderName in api/aigateway/guardrail.
func CheckHeaderName(namespace, guardrailName, checkName string) string {
	return guardrailapi.CheckHeaderName(namespace, guardrailName, checkName)
}
