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
	"reflect"
	"strings"
	"testing"

	"github.com/go-logr/logr"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestResolveExtProcResponseBodyMode(t *testing.T) {
	cases := []struct {
		name string
		set  bool
		raw  string
		want string
	}{
		{name: "absent", want: ""},
		{name: "empty", set: true, raw: "  ", want: ""},
		{name: "streamed", set: true, raw: "STREAMED", want: "STREAMED"},
		{name: "streamed lower", set: true, raw: "streamed", want: "STREAMED"},
		{name: "none", set: true, raw: "NONE", want: "NONE"},
		{name: "buffered", set: true, raw: "BUFFERED", want: "BUFFERED"},
		{name: "invalid", set: true, raw: "FULL_DUPLEX_STREAMED", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mtc := &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": "maas.opendatahub.io/v1alpha1",
				"kind":       "MaasTenantConfig",
				"metadata":   map[string]any{"name": "default-tenant", "namespace": "models-as-a-service"},
			}}
			if tc.set {
				mtc.SetAnnotations(map[string]string{AnnotationExtProcResponseBodyMode: tc.raw})
			}
			if got := resolveExtProcResponseBodyMode(mtc, logr.Discard()); got != tc.want {
				t.Fatalf("resolveExtProcResponseBodyMode() = %q, want %q", got, tc.want)
			}
		})
	}
	if got := resolveExtProcResponseBodyMode(nil, logr.Discard()); got != "" {
		t.Fatalf("resolveExtProcResponseBodyMode(nil) = %q, want unset", got)
	}
}

func TestConstrainExtProcResponseBodyMode(t *testing.T) {
	translation := extProcResponseNeeds{apiTranslation: true}
	released := extProcResponseNeeds{releasedPlugins: true}
	output := extProcResponseNeeds{outputChecks: true}
	cases := []struct {
		name      string
		requested string
		needs     extProcResponseNeeds
		want      string
		cause     responseModeCause
	}{
		// Unset: never STREAMED, the mode that fails next to the EPP on Envoy 1.36.
		{name: "unset turns the response path off", want: "NONE", cause: causeNoResponseNeeds},
		{name: "unset with apiTranslation buffers", needs: translation, want: "BUFFERED", cause: causeAPITranslation},
		{name: "unset with a released plugins ConfigMap buffers", needs: released, want: "BUFFERED", cause: causeReleasedPlugins},
		{
			name:  "unset with apiTranslation and a released plugins ConfigMap names apiTranslation",
			needs: extProcResponseNeeds{apiTranslation: true, releasedPlugins: true}, want: "BUFFERED", cause: causeAPITranslation,
		},
		{name: "unset with output callouts buffers", needs: output, want: "BUFFERED", cause: causeOutputChecks},
		{name: "explicit none", requested: "NONE", want: "NONE", cause: causeAnnotation},
		{name: "explicit none with apiTranslation buffers", requested: "NONE", needs: translation, want: "BUFFERED", cause: causeAPITranslation},
		{name: "explicit none wins over a released plugins ConfigMap", requested: "NONE", needs: released, want: "NONE", cause: causeAnnotation},
		{name: "explicit none with output callouts buffers", requested: "NONE", needs: output, want: "BUFFERED", cause: causeOutputChecks},
		{name: "explicit buffered", requested: "BUFFERED", want: "BUFFERED", cause: causeAnnotation},
		{name: "explicit buffered with output callouts", requested: "BUFFERED", needs: output, want: "BUFFERED", cause: causeOutputChecks},
		{name: "explicit streamed", requested: "STREAMED", want: "STREAMED", cause: causeAnnotation},
		{name: "explicit streamed with apiTranslation", requested: "STREAMED", needs: translation, want: "STREAMED", cause: causeAnnotation},
		{name: "explicit streamed with output callouts buffers", requested: "STREAMED", needs: output, want: "BUFFERED", cause: causeOutputChecks},
		// apiTranslation normally rejects Output checks before they remain as
		// response hooks; if both are set the Output requirement decides.
		{
			name: "output callouts win over the apiTranslation none fallback", requested: "NONE",
			needs: extProcResponseNeeds{apiTranslation: true, outputChecks: true}, want: "BUFFERED", cause: causeOutputChecks,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, cause := constrainExtProcResponseBodyMode(tc.requested, tc.needs)
			if got != tc.want || cause != tc.cause {
				t.Fatalf("constrainExtProcResponseBodyMode(%q, %+v) = %q, %q, want %q, %q", tc.requested, tc.needs, got, cause, tc.want, tc.cause)
			}
			if overridden := tc.requested != "" && got != tc.requested; overridden && responseModeOverrideReason(cause) == "" {
				t.Fatalf("responseModeOverrideReason(%q) is empty, but %q is overridden", cause, tc.requested)
			}
		})
	}
}

func TestSharedIPPResponseProcessingMode(t *testing.T) {
	for body, wantHeader := range map[string]string{"NONE": "SKIP", "BUFFERED": "SEND", "STREAMED": "SEND"} {
		modes, ok := sharedIPPResponseProcessingMode(body)
		if !ok {
			t.Fatalf("sharedIPPResponseProcessingMode(%q) rejected a supported mode", body)
		}
		if modes["response_header_mode"] != wantHeader || modes["response_body_mode"] != body || modes["response_trailer_mode"] != "SKIP" || len(modes) != 3 {
			t.Fatalf("sharedIPPResponseProcessingMode(%q) = %v, want %s/%s/SKIP", body, modes, wantHeader, body)
		}
	}
	for _, body := range []string{"", "FULL_DUPLEX_STREAMED", "none"} {
		if modes, ok := sharedIPPResponseProcessingMode(body); ok {
			t.Fatalf("sharedIPPResponseProcessingMode(%q) = %v, want rejected", body, modes)
		}
	}
}

func TestCalloutsNeedResponseBody(t *testing.T) {
	if calloutsNeedResponseBody(nil) {
		t.Fatal("empty callouts need response body")
	}
	if calloutsNeedResponseBody([]nemoCallout{{checks: []nemoCheck{{request: true}}}}) {
		t.Fatal("request-only callouts need response body")
	}
	if !calloutsNeedResponseBody([]nemoCallout{{checks: []nemoCheck{{response: true}}}}) {
		t.Fatal("output callouts do not need response body")
	}
}

// sharedExtProcResourcesFixture is the shared post-auth plugin ConfigMap,
// Deployment and EnvoyFilter configureSharedExtProc rewrites.
func sharedExtProcResourcesFixture(tenantID, gatewayNamespace string) []unstructured.Unstructured {
	return []unstructured.Unstructured{
		{Object: map[string]any{
			"apiVersion": "v1", "kind": "ConfigMap",
			"metadata": map[string]any{"name": PayloadProcessingPluginsConfigMapForTenant(tenantID), "namespace": gatewayNamespace},
			"data":     map[string]any{"extproc.yaml": "old"},
		}},
		{Object: map[string]any{
			"apiVersion": "apps/v1", "kind": "Deployment",
			"metadata": map[string]any{"name": PayloadProcessingDeploymentName(tenantID), "namespace": gatewayNamespace},
			"spec": map[string]any{"template": map[string]any{
				"metadata": map[string]any{"annotations": map[string]any{}},
				"spec":     map[string]any{"containers": []any{map[string]any{"name": "payload-processing"}}},
			}},
		}},
		sharedEnvoyFilterFixture(tenantID, gatewayNamespace),
	}
}

func TestConfigureSharedExtProcRendersResponseModes(t *testing.T) {
	for _, mode := range []string{"NONE", "BUFFERED", "STREAMED"} {
		t.Run(mode, func(t *testing.T) {
			resources := sharedExtProcResourcesFixture("redteam", "openshift-ingress")
			if err := configureSharedExtProc(resources, "redteam", "openshift-ingress", false, DefaultExtProcMaxBodyBytes, mode); err != nil {
				t.Fatal(err)
			}
			assertSharedResponseMode(t, resources[2], mode, false)
		})
	}
}

// The reconciler renders a first mode before the guardrail callouts are known
// and may render a second one over it on the same objects.
func TestConfigureSharedExtProcResponseModeRerendersOverPreviousMode(t *testing.T) {
	for _, modes := range [][2]string{{"NONE", "BUFFERED"}, {"BUFFERED", "NONE"}, {"STREAMED", "NONE"}} {
		t.Run(modes[0]+" then "+modes[1], func(t *testing.T) {
			resources := sharedExtProcResourcesFixture("redteam", "openshift-ingress")
			for _, mode := range modes {
				if err := configureSharedExtProcResponseMode(resources, "redteam", mode, false); err != nil {
					t.Fatal(err)
				}
			}
			assertSharedResponseMode(t, resources[2], modes[1], false)
		})
	}
}

func TestConfigureSharedExtProcRejectsUnknownResponseMode(t *testing.T) {
	for _, mode := range []string{"", "FULL_DUPLEX_STREAMED"} {
		resources := sharedExtProcResourcesFixture("redteam", "openshift-ingress")
		if err := configureSharedExtProcResponseMode(resources, "redteam", mode, false); err == nil {
			t.Fatalf("configureSharedExtProcResponseMode(%q) succeeded, want an error", mode)
		}
	}
}

func TestConfigureSharedExtProcBuffersNoneWithAPITranslation(t *testing.T) {
	resources := sharedExtProcResourcesFixture("redteam", "openshift-ingress")
	mode, _ := constrainExtProcResponseBodyMode("NONE", extProcResponseNeeds{apiTranslation: true})
	if err := configureSharedExtProc(resources, "redteam", "openshift-ingress", true, DefaultExtProcMaxBodyBytes, mode); err != nil {
		t.Fatal(err)
	}
	assertSharedResponseMode(t, resources[2], ExtProcResponseBodyModeBuffered, true)
}

func TestConfigureSharedExtProcForcesBufferedWithOutputCallouts(t *testing.T) {
	needs := extProcResponseNeeds{outputChecks: calloutsNeedResponseBody([]nemoCallout{
		{checks: []nemoCheck{{name: "jail", response: true}}},
	})}
	for _, requested := range []string{"", "NONE", "STREAMED"} {
		t.Run("requested "+requested, func(t *testing.T) {
			resources := []unstructured.Unstructured{sharedEnvoyFilterFixture("redteam", "openshift-ingress")}
			mode, _ := constrainExtProcResponseBodyMode(requested, needs)
			if err := configureSharedExtProcResponseMode(resources, "redteam", mode, false); err != nil {
				t.Fatal(err)
			}
			assertSharedResponseMode(t, resources[0], ExtProcResponseBodyModeBuffered, false)
		})
	}
}

func TestSharedPluginsConfigMapReleased(t *testing.T) {
	const tenantID, gatewayNamespace = "redteam", "openshift-ingress"
	liveConfigMap := func(annotations, data map[string]string) *unstructured.Unstructured {
		cm := &unstructured.Unstructured{}
		cm.SetGroupVersionKind(gvkConfigMap)
		cm.SetName(PayloadProcessingPluginsConfigMapForTenant(tenantID))
		cm.SetNamespace(gatewayNamespace)
		cm.SetAnnotations(annotations)
		if err := unstructured.SetNestedStringMap(cm.Object, data, "data"); err != nil {
			t.Fatal(err)
		}
		return cm
	}
	released := map[string]string{AnnotationManaged: "false"}
	cases := []struct {
		name  string
		live  *unstructured.Unstructured
		force bool
		want  bool
	}{
		{name: "missing", want: false},
		{name: "managed", live: liveConfigMap(nil, map[string]string{"extproc.yaml": "server: {}\n"}), want: false},
		{name: "managed=false", live: liveConfigMap(released, map[string]string{"extproc.yaml": "server: {}\n"}), want: true},
		{
			name: "managed=false praxis ConfigMap under force migration",
			live: liveConfigMap(released, map[string]string{"extproc.yaml": "server: {}\n"}), force: true, want: true,
		},
		{
			name: "managed=false IPP leftover under force migration is overwritten",
			live: liveConfigMap(released, map[string]string{ippProcessingConfigKey: "kind: PayloadProcessorConfig\n"}), force: true, want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			builder := fake.NewClientBuilder().WithScheme(mtcSchemeForTests())
			if tc.live != nil {
				builder = builder.WithObjects([]client.Object{tc.live}...)
			}
			live := builder.Build()
			mtc := NewMaasTenantConfig()
			if tc.force {
				mtc.SetAnnotations(map[string]string{AnnotationForcePayloadProcessingMigration: "true"})
			}
			r := &Reconciler{Client: fake.NewClientBuilder().WithScheme(mtcSchemeForTests()).Build(), APIReader: live}
			got, err := r.sharedPluginsConfigMapReleased(t.Context(), mtc, sharedExtProcResourcesFixture(tenantID, gatewayNamespace), tenantID, gatewayNamespace)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("sharedPluginsConfigMapReleased() = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestApplySharedResponseModeRerendersOnlyWhenTheModeChanges(t *testing.T) {
	// Given a filter rendered NONE before the callouts were known.
	resources := []unstructured.Unstructured{sharedEnvoyFilterFixture("redteam", "openshift-ingress")}
	if err := configureSharedExtProcResponseMode(resources, "redteam", ExtProcResponseBodyModeNone, false); err != nil {
		t.Fatal(err)
	}
	before := resources[0].DeepCopy()

	// When no Output check remains, the filter is left as rendered.
	mode, cause, err := applySharedResponseMode(logr.Discard(), resources, "redteam", false, "", extProcResponseNeeds{}, ExtProcResponseBodyModeNone)
	if err != nil {
		t.Fatal(err)
	}
	if mode != ExtProcResponseBodyModeNone || cause != causeNoResponseNeeds {
		t.Fatalf("applySharedResponseMode = %q, %q, want NONE, %q", mode, cause, causeNoResponseNeeds)
	}
	if !reflect.DeepEqual(resources[0].Object, before.Object) {
		t.Fatal("applySharedResponseMode re-rendered an unchanged mode")
	}

	// When an Output check remains, the filter is re-rendered BUFFERED.
	mode, cause, err = applySharedResponseMode(logr.Discard(), resources, "redteam", false, "", extProcResponseNeeds{outputChecks: true}, ExtProcResponseBodyModeNone)
	if err != nil {
		t.Fatal(err)
	}
	if mode != ExtProcResponseBodyModeBuffered || cause != causeOutputChecks {
		t.Fatalf("applySharedResponseMode = %q, %q, want BUFFERED, %q", mode, cause, causeOutputChecks)
	}
	assertSharedResponseMode(t, resources[0], ExtProcResponseBodyModeBuffered, false)
}

func TestReportSharedResponseMode(t *testing.T) {
	translation := extProcResponseNeeds{apiTranslation: true}
	cases := []struct {
		name       string
		annotation string
		needs      extProcResponseNeeds
		// want is "<type> <reason>" per Event, in order; notes must contain
		// the matching notes entry.
		want  []string
		notes []string
	}{
		{
			name: "unset without translation turns responses off",
			want: []string{"Normal IPPResponseOff"}, notes: []string{"SKIP/NONE/SKIP"},
		},
		{
			name: "unset with translation buffers", needs: translation,
			want: []string{"Normal IPPResponseBufferedForAPITranslation"}, notes: []string{"SEND/BUFFERED/SKIP (header/body/trailer): API translation"},
		},
		{
			name: "unset with a released plugins ConfigMap buffers", needs: extProcResponseNeeds{releasedPlugins: true},
			want:  []string{"Normal IPPResponseBufferedForReleasedPlugins"},
			notes: []string{AnnotationManaged + "=false"},
		},
		{
			name: "an invalid value is ignored", annotation: "FULL_DUPLEX_STREAMED",
			want:  []string{"Warning IPPResponseModeInvalid", "Normal IPPResponseOff"},
			notes: []string{`"FULL_DUPLEX_STREAMED"`, "SKIP/NONE/SKIP"},
		},
		{
			name: "none with translation is overridden", annotation: "NONE", needs: translation,
			want:  []string{"Warning IPPResponseModeOverridden", "Normal IPPResponseBufferedForAPITranslation"},
			notes: []string{"requests NONE, but the shared ipp filter uses BUFFERED: API translation", "SEND/BUFFERED/SKIP"},
		},
		{
			name: "streamed with Output checks is overridden", annotation: "streamed", needs: extProcResponseNeeds{outputChecks: true},
			want:  []string{"Warning IPPResponseModeOverridden", "Normal IPPResponseBufferedForOutputChecks"},
			notes: []string{"requests STREAMED, but the shared ipp filter uses BUFFERED: Output-phase", "SEND/BUFFERED/SKIP"},
		},
		{
			name: "explicit streamed warns about Envoy 1.36 in the Normal Event", annotation: "STREAMED",
			want: []string{"Normal IPPResponseModeFromAnnotation"}, notes: []string{"SEND/STREAMED/SKIP", "envoy#45355"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mtc := newMTC(DefaultAITenantName, "", PayloadProcessingBackendPraxis, DefaultAITenantName, "ai-tenants")
			if tc.annotation != "" {
				annotations := mtc.GetAnnotations()
				if annotations == nil {
					annotations = map[string]string{}
				}
				annotations[AnnotationExtProcResponseBodyMode] = tc.annotation
				mtc.SetAnnotations(annotations)
			}
			requested := resolveExtProcResponseBodyMode(mtc, logr.Discard())
			mode, cause := constrainExtProcResponseBodyMode(requested, tc.needs)
			recorder := events.NewFakeRecorder(len(tc.want) + 1)
			r := &Reconciler{Recorder: recorder}

			r.reportSharedResponseMode(mtc, requested, mode, cause)

			close(recorder.Events)
			var got []string
			for event := range recorder.Events {
				got = append(got, event)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("events = %q, want %q", got, tc.want)
			}
			for i, event := range got {
				eventType, rest, _ := strings.Cut(event, " ")
				reason, note, _ := strings.Cut(rest, " ")
				if eventType+" "+reason != tc.want[i] || !strings.Contains(note, tc.notes[i]) {
					t.Fatalf("event %d = %q, want %q with a note containing %q", i, event, tc.want[i], tc.notes[i])
				}
				// events.k8s.io/v1 rejects notes over 1 kB.
				if len(note) > 1024 {
					t.Fatalf("event %d note is %d bytes, over the 1 kB limit", i, len(note))
				}
			}
		})
	}

	// Without a recorder nothing is reported, and nothing panics.
	(&Reconciler{}).reportSharedResponseMode(newMTC(DefaultAITenantName, "", PayloadProcessingBackendPraxis, DefaultAITenantName, "ai-tenants"), "", ExtProcResponseBodyModeNone, causeNoResponseNeeds)
}
