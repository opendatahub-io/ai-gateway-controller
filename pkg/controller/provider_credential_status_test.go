package controller

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apiMeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/yaml"

	"github.com/opendatahub-io/ai-gateway-controller/api/inference/v1alpha1"
	"github.com/opendatahub-io/ai-gateway-controller/pkg/resolver"
)

// TestProviderPhaseValuesAreAllowedByCRDSchema guards against the reconciler
// writing a status.phase the shipped CRD enum rejects: a value outside the
// enum makes the API server refuse every status update for the provider,
// error-looping the reconcile with a frozen status (the failure mode this
// suite's fake client cannot catch, because it does not enforce schemas).
func TestProviderPhaseValuesAreAllowedByCRDSchema(t *testing.T) {
	data, err := os.ReadFile("../../config/crd/bases/inference.opendatahub.io_externalproviders.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var crd apiextensionsv1.CustomResourceDefinition
	if err := yaml.Unmarshal(data, &crd); err != nil {
		t.Fatal(err)
	}
	properties := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["status"].Properties
	phase, ok := properties["phase"]
	if !ok || len(phase.Enum) == 0 {
		t.Fatal("shipped CRD has no status.phase enum")
	}
	allowed := map[string]bool{}
	for _, value := range phase.Enum {
		allowed[string(value.Raw)] = true
	}
	// Every phase the reconciler writes by name.
	for _, written := range []string{
		providerPhasePending,
		providerPhaseFailed,
		providerPhaseCredentialMissing,
		resolver.PhaseReady,
	} {
		if !allowed[`"`+written+`"`] {
			t.Fatalf("the reconciler writes provider status phase %q, but the shipped CRD enum does not allow it; the API server would reject every status update for such a provider (allowed: %v)", written, phase.Enum)
		}
	}
}

// TestSoleInheritingModelReportsUnreadyProviderCredential covers the
// single-model case: when a model's only route inherits the credential of a
// foreign provider whose own Secret is missing, the model must report the
// upstream credential dependency (reason ProviderCredentialNotReady and
// ProviderCredentialResolved=False), not a generic provider failure with the
// condition claiming the credentials are resolved.
func TestSoleInheritingModelReportsUnreadyProviderCredential(t *testing.T) {
	// The shared provider's own Secret is missing, and no sibling model
	// resolves another route for the tenant.
	sharedProvider, _ := attachmentProvider("shared")
	inheriting := referenceProvider(attachmentModel("inherit", "tenant-b", "inherit-model", time.Unix(100, 0)), "shared")
	objects := append([]client.Object{sharedProvider, inheriting, referenceGrant("shared", "tenant-b", "")},
		attachmentTenantObjects("tenant-b", "tenant-b", gatewayB, "praxis")...)
	r := attachmentReconciler(t, objects...)
	// A sole model with no resolved routes leaves ErrNoRoutes for the tenant;
	// the model status is still written before it surfaces.
	if _, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(inheriting)}); err != nil && !errors.Is(err, resolver.ErrNoRoutes) {
		t.Fatalf("reconcile %s/%s: %v", inheriting.Namespace, inheriting.Name, err)
	}

	got := getModel(t, r, inheriting)
	if reason := readyReason(got); reason != reasonProviderCredentialNotReady {
		t.Fatalf("model reason = %q, want %q (message %q)", reason, reasonProviderCredentialNotReady, readyMessage(got))
	}
	credential := apiMeta.FindStatusCondition(got.Status.Conditions, conditionProviderCredential)
	if credential == nil || credential.Status != metav1.ConditionFalse || credential.Reason != reasonProviderCredentialNotReady {
		t.Fatalf("ProviderCredentialResolved = %#v, want False/%s while the inherited provider credential is missing", credential, reasonProviderCredentialNotReady)
	}

	// Creating the provider's Secret recovers the model without intervention.
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "openai-key", Namespace: "shared"}, Data: map[string][]byte{"api-key": []byte("sk-shared")}}
	if err := r.Create(context.Background(), secret); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ReconcileProvider(context.Background(), reconcile.Request{NamespacedName: client.ObjectKey{Namespace: "shared", Name: "openai"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(inheriting)}); err != nil {
		t.Fatal(err)
	}
	got = getModel(t, r, inheriting)
	if reason := readyReason(got); reason == reasonProviderCredentialNotReady {
		t.Fatalf("model still reports %q after the provider Secret was created", reason)
	}
	credential = apiMeta.FindStatusCondition(got.Status.Conditions, conditionProviderCredential)
	if credential == nil || credential.Status != metav1.ConditionTrue {
		t.Fatalf("ProviderCredentialResolved = %#v, want True after the provider Secret was created", credential)
	}
}

// TestReadyProviderGainsCredentialConditionOnUpgrade covers a provider that
// was reported Ready before this controller version and carries no
// CredentialResolved condition: an unchanged phase and generation must not
// suppress the patch that first records the condition.
func TestReadyProviderGainsCredentialConditionOnUpgrade(t *testing.T) {
	provider := &v1alpha1.ExternalProvider{
		ObjectMeta: metav1.ObjectMeta{Name: "provider", Namespace: "tenant-a", UID: "provider-uid",
			Generation: 1},
		Spec: v1alpha1.ExternalProviderSpec{
			Provider: "openai", Endpoint: "api.example.com",
			Auth: v1alpha1.AuthConfig{Type: "apikey", SecretRef: v1alpha1.NameReference{Name: "credentials"}},
		},
		Status: v1alpha1.ExternalProviderStatus{Phase: resolver.PhaseReady},
	}
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "credentials", Namespace: "tenant-a"}, Data: map[string][]byte{"api-key": []byte("sk-valid")}}
	ait := controllerAITenant("tenant", "models-as-a-service", "tenant-a", "gateway", "tenant-a")
	mtc := controllerMaasTenantConfig("tenant-a", "tenant", "models-as-a-service", "praxis")
	r := controllerTestClient(t, provider, secret, ait, mtc)
	r.Namespace, r.GatewayName, r.GatewayNamespace, r.Network = "tenant-a", "gateway", "tenant-a", "external-model"
	for i := 0; i < 2; i++ {
		if _, err := r.ReconcileProvider(context.Background(), reconcile.Request{NamespacedName: client.ObjectKey{Namespace: "tenant-a", Name: "provider"}}); err != nil {
			t.Fatal(err)
		}
	}
	var got v1alpha1.ExternalProvider
	if err := r.Get(context.Background(), client.ObjectKey{Namespace: "tenant-a", Name: "provider"}, &got); err != nil {
		t.Fatal(err)
	}
	credential := apiMeta.FindStatusCondition(got.Status.Conditions, conditionCredentialResolved)
	if credential == nil || credential.Status != metav1.ConditionTrue {
		t.Fatalf("CredentialResolved = %#v, want True recorded on an already-Ready provider", credential)
	}
}
