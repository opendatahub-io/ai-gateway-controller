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

package tenant

import (
	"fmt"
	"strings"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Envoy ExtProc BodySendMode values this controller applies to the shared ipp
// filter's response path.
const (
	ExtProcResponseBodyModeNone     = "NONE"
	ExtProcResponseBodyModeStreamed = "STREAMED"
	// ExtProcResponseBodyModeBuffered is also the mode Praxis needs to
	// evaluate Output-phase AIGuardrail checks (StreamBuffer on the response
	// path).
	ExtProcResponseBodyModeBuffered = "BUFFERED"
)

var allowedExtProcResponseBodyModes = map[string]struct{}{
	ExtProcResponseBodyModeNone:     {},
	ExtProcResponseBodyModeStreamed: {},
	ExtProcResponseBodyModeBuffered: {},
}

// resolveExtProcResponseBodyMode reads AnnotationExtProcResponseBodyMode from
// the MaasTenantConfig. It returns "" when the annotation is absent, empty or
// invalid, which leaves the choice to constrainExtProcResponseBodyMode;
// invalid values also log a warning.
func resolveExtProcResponseBodyMode(mtc *unstructured.Unstructured, log logr.Logger) string {
	if mtc == nil {
		return ""
	}
	raw, ok := mtc.GetAnnotations()[AnnotationExtProcResponseBodyMode]
	if !ok || strings.TrimSpace(raw) == "" {
		return ""
	}
	value := strings.ToUpper(strings.TrimSpace(raw))
	if _, allowed := allowedExtProcResponseBodyModes[value]; !allowed {
		log.Info("Ignoring invalid ExtProc response body mode annotation",
			"annotation", AnnotationExtProcResponseBodyMode,
			"value", raw,
		)
		return ""
	}
	log.Info("Applying the ExtProc response body mode annotation",
		"annotation", AnnotationExtProcResponseBodyMode,
		"value", value,
	)
	return value
}

// extProcResponseNeeds are the tenant facts that decide whether the shared
// ipp filter needs the response path.
type extProcResponseNeeds struct {
	// apiTranslation: Anthropic Messages translation rewrites response bodies.
	apiTranslation bool
	// releasedPlugins: the shared plugins ConfigMap is left to the admin
	// (opendatahub.io/managed=false), so its response filters are unknown.
	releasedPlugins bool
	// outputChecks: Output-phase guardrail checks remain after infra pinning.
	outputChecks bool
}

// responseModeCause is the rule that picked the shared ipp response body mode,
// and the reason of the Normal Event that reports it. The events API folds
// repeated Events into a series by reason and action, not by message, so each
// rule needs its own reason: a series started by one rule would otherwise keep
// its message after another rule takes over.
type responseModeCause string

const (
	// causeNoResponseNeeds: the annotation is unset and nothing needs the
	// response body.
	causeNoResponseNeeds responseModeCause = "IPPResponseOff"
	causeOutputChecks    responseModeCause = "IPPResponseBufferedForOutputChecks"
	causeAPITranslation  responseModeCause = "IPPResponseBufferedForAPITranslation"
	causeReleasedPlugins responseModeCause = "IPPResponseBufferedForReleasedPlugins"
	// causeAnnotation: the requested annotation value is kept.
	causeAnnotation responseModeCause = "IPPResponseModeFromAnnotation"
)

// Warning Event reasons for an AnnotationExtProcResponseBodyMode value that
// doesn't take effect.
const (
	reasonIPPResponseModeInvalid    = "IPPResponseModeInvalid"
	reasonIPPResponseModeOverridden = "IPPResponseModeOverridden"
)

// constrainExtProcResponseBodyMode picks the shared ipp response body mode
// from the requested annotation value ("" when unset) and the tenant's needs,
// and returns it with the rule that picked it. A mode that differs from a
// requested value overrides the annotation.
//
// On Envoy 1.36 (OCP 4.22) a STREAMED or NONE-with-header-SEND ipp response
// next to the EPP's full-duplex ext_proc ends responses early (envoy#47449),
// so an unset annotation never selects STREAMED: response processing is off
// (NONE) unless something needs the body, and then it is BUFFERED.
//   - Output-phase callouts force BUFFERED over any request: Praxis only runs
//     Output guards on a buffered body. With apiTranslation enabled, Output
//     checks are unsupported and should not reach this path.
//   - Unset: BUFFERED with apiTranslation or a released plugins ConfigMap,
//     NONE otherwise. apiTranslation is checked first, so releasing or
//     reclaiming the ConfigMap doesn't change a translation tenant's cause.
//   - NONE with apiTranslation becomes BUFFERED: Messages translation needs
//     response body callbacks.
//   - Any other requested value is kept; STREAMED is the caller's choice.
func constrainExtProcResponseBodyMode(requested string, needs extProcResponseNeeds) (string, responseModeCause) {
	switch {
	case needs.outputChecks:
		return ExtProcResponseBodyModeBuffered, causeOutputChecks
	case requested == "" && needs.apiTranslation:
		return ExtProcResponseBodyModeBuffered, causeAPITranslation
	case requested == "" && needs.releasedPlugins:
		return ExtProcResponseBodyModeBuffered, causeReleasedPlugins
	case requested == "":
		return ExtProcResponseBodyModeNone, causeNoResponseNeeds
	case requested == ExtProcResponseBodyModeNone && needs.apiTranslation:
		return ExtProcResponseBodyModeBuffered, causeAPITranslation
	default:
		return requested, causeAnnotation
	}
}

// responseModeOverrideReason says why cause replaces a requested annotation
// value. Only Output checks and API translation override one.
func responseModeOverrideReason(cause responseModeCause) string {
	switch cause {
	case causeOutputChecks:
		return "Output-phase guardrail checks need a buffered response body"
	case causeAPITranslation:
		return "API translation needs response body callbacks"
	case causeNoResponseNeeds, causeReleasedPlugins, causeAnnotation:
	}
	return ""
}

// applySharedResponseMode picks the shared ipp response body mode from the
// tenant's final needs and re-renders the shared ipp filter when it differs
// from rendered, the mode picked before the guardrail callouts were known. It
// returns the mode with the rule that picked it, and logs when the requested
// annotation value is overridden.
func applySharedResponseMode(
	log logr.Logger,
	resources []unstructured.Unstructured,
	tenantID string,
	apiTranslation bool,
	requested string,
	needs extProcResponseNeeds,
	rendered string,
) (string, responseModeCause, error) {
	mode, cause := constrainExtProcResponseBodyMode(requested, needs)
	if requested != "" && requested != mode {
		log.Info("Overriding the ExtProc response body mode annotation",
			"annotation", AnnotationExtProcResponseBodyMode,
			"requested", requested,
			"effective", mode,
			"reason", responseModeOverrideReason(cause),
		)
	}
	if mode == rendered {
		return mode, cause, nil
	}
	return mode, cause, configureSharedExtProcResponseMode(resources, tenantID, mode, apiTranslation)
}

// reportSharedResponseMode publishes the applied shared ipp response mode as a
// Normal Event on the MaasTenantConfig, after a Warning when the annotation is
// invalid or overridden, so the choice is visible without controller logs.
// requested is the resolved annotation value. It runs on every apply: the
// recorder folds repeats into a series, while an Event sent only on change
// would be lost when the reconcile fails after the apply, would never fire for
// a tenant whose mode stays the same through an upgrade, and would expire with
// the Event TTL.
func (r *Reconciler) reportSharedResponseMode(mtc *unstructured.Unstructured, requested, mode string, cause responseModeCause) {
	if r.Recorder == nil {
		return
	}
	if raw := strings.TrimSpace(mtc.GetAnnotations()[AnnotationExtProcResponseBodyMode]); raw != "" && requested == "" {
		r.Recorder.Eventf(mtc, nil, corev1.EventTypeWarning, reasonIPPResponseModeInvalid, applyPraxisAction,
			"Ignoring %s=%q: the allowed values are NONE, BUFFERED and STREAMED.", AnnotationExtProcResponseBodyMode, raw)
	}
	if requested != "" && requested != mode {
		r.Recorder.Eventf(mtc, nil, corev1.EventTypeWarning, reasonIPPResponseModeOverridden, applyPraxisAction,
			"%s requests %s, but the shared ipp filter uses %s: %s.",
			AnnotationExtProcResponseBodyMode, requested, mode, responseModeOverrideReason(cause))
	}
	r.Recorder.Eventf(mtc, nil, corev1.EventTypeNormal, string(cause), applyPraxisAction, "%s", sharedResponseModeNote(mode, cause))
}

// sharedResponseModeNote describes the shared ipp response modes for mode, the
// rule that picked them and what they cost.
func sharedResponseModeNote(mode string, cause responseModeCause) string {
	var why string
	switch cause {
	case causeNoResponseNeeds:
		why = "nothing needs the response body, as API translation is off, no Output-phase guardrail check applies " +
			"and the controller manages the plugins ConfigMap"
	case causeOutputChecks:
		why = "Output-phase guardrail checks need the whole response body"
	case causeAPITranslation:
		why = "API translation rewrites response bodies"
	case causeReleasedPlugins:
		why = fmt.Sprintf("the plugins ConfigMap has %s=false, so the controller can't tell whether its filters need responses "+
			"(set %s to NONE if they don't)", AnnotationManaged, AnnotationExtProcResponseBodyMode)
	case causeAnnotation:
		why = "the " + AnnotationExtProcResponseBodyMode + " annotation asks for it"
	}
	var cost string
	switch mode {
	case ExtProcResponseBodyModeNone:
		cost = "Responses carry no X-Request-ID header, and no Praxis response filter runs."
	case ExtProcResponseBodyModeBuffered:
		cost = fmt.Sprintf("Server-sent events reach the client only when the stream ends, and responses larger than "+
			"the ExtProc body limit (%s, 10 MiB by default) fail.", AnnotationExtProcMaxBodyBytes)
	case ExtProcResponseBodyModeStreamed:
		cost = "On Envoy 1.36 (OpenShift 4.22) without envoy#45355, a streamed ipp response next to the EPP " +
			"returns empty or cut responses."
	}
	modes, _ := sharedIPPResponseProcessingMode(mode)
	return fmt.Sprintf("The shared ipp filter processes responses with %s/%s/%s (header/body/trailer): %s. %s",
		modes["response_header_mode"], mode, modes["response_trailer_mode"], why, cost)
}

// sharedIPPResponseProcessingMode returns the response fields of the shared
// ipp processing_mode for a body mode, or false for an unknown one. Body NONE
// also skips response headers: Praxis answers response headers at once, and
// that reply alone ends responses early next to the EPP on Envoy 1.36. No
// filter in the shared chain reads response trailers.
func sharedIPPResponseProcessingMode(bodyMode string) (map[string]string, bool) {
	if _, ok := allowedExtProcResponseBodyModes[bodyMode]; !ok {
		return nil, false
	}
	headerMode := "SEND"
	if bodyMode == ExtProcResponseBodyModeNone {
		headerMode = "SKIP"
	}
	return map[string]string{
		"response_header_mode":  headerMode,
		"response_body_mode":    bodyMode,
		"response_trailer_mode": "SKIP",
	}, true
}

// calloutsNeedResponseBody reports whether any accepted callout still has an
// Output-phase check after infra pinning (closed stand-ins are request-only).
func calloutsNeedResponseBody(callouts []nemoCallout) bool {
	for _, c := range callouts {
		for _, check := range c.checks {
			if check.response {
				return true
			}
		}
	}
	return false
}
