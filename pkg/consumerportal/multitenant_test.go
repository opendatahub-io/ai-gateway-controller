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

package consumerportal

import (
	"context"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/opendatahub-io/ai-gateway-controller/pkg/tenant"
)

// Multi-tenant portal tests (RHAI-149713): every AITenant serves its own
// portal, isolated from every other tenant's.

const (
	testTenantBName      = "tenant-b"
	testTenantBNamespace = "tenant-b"
	testGatewayBName     = "maas-tenant-b-gateway"
	testHostnameB        = "maas-tenant-b.apps.example.com"
)

// newTenantB returns a second, fully independent AITenant.
func newTenantB(oidc bool) *unstructured.Unstructured {
	u := tenant.NewAITenant()
	u.SetName(testTenantBName)
	u.SetNamespace(testAITenantNS)
	spec := map[string]any{}
	if oidc {
		spec["oidc"] = map[string]any{"issuerUrl": "https://keycloak.apps.example.com/realms/tenant-b", "clientId": "test-client"}
	}
	u.Object["spec"] = spec
	u.Object["status"] = map[string]any{
		"phase":           tenant.AITenantPhaseActive,
		"tenantNamespace": testTenantBNamespace,
		"gatewayRef":      map[string]any{"name": testGatewayBName, "namespace": testGatewayNamespace},
		"conditions": []any{map[string]any{
			"type":               tenant.AITenantConditionReady,
			"status":             "True",
			"observedGeneration": u.GetGeneration(),
		}},
	}
	return u
}

// newTenantBMTC returns the MaasTenantConfig of the second AITenant, in the
// second tenant's own namespace. Its infrastructure namespace is the default
// tenant's: maas-controller runs every tenant's maas-api in one shared
// namespace, which is exactly where per-tenant portal names must not collide.
func newTenantBMTC() *unstructured.Unstructured {
	u := tenant.NewMaasTenantConfig()
	u.SetName(tenant.MaasTenantConfigInstanceName)
	u.SetNamespace(testTenantBNamespace)
	u.SetLabels(map[string]string{
		tenant.LabelManagedByAITenant: "true",
		tenant.LabelTenantName:        testTenantBName,
	})
	u.SetAnnotations(map[string]string{
		tenant.AnnotationAITenantName:      testTenantBName,
		tenant.AnnotationAITenantNamespace: testAITenantNS,
	})
	u.Object["status"] = map[string]any{"infraNamespace": testInfraNamespace}
	return u
}

func newTenantBGateway() *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(gvkGateway)
	u.SetName(testGatewayBName)
	u.SetNamespace(testGatewayNamespace)
	u.Object["spec"] = map[string]any{"listeners": []any{httpsListener(testHostnameB)}}
	return u
}

// tenantBNames are the second tenant's derived portal names.
var tenantBNames = portalNamesFor(testTenantBName)

func reconcileMTCIn(t *testing.T, r *Reconciler, namespace string) {
	t.Helper()
	_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{
		Namespace: namespace, Name: tenant.MaasTenantConfigInstanceName,
	}})
	if err != nil {
		t.Fatalf("Reconcile %s: %v", namespace, err)
	}
}

// TestReconcileServesPortalForEveryTenant reconciles two tenants side by side
// — the default tenant on OIDC, the second on OpenShift sign-in — and asserts
// each gets its own complete portal under its own names, and that each
// AITenant reports its own proxy health.
func TestReconcileServesPortalForEveryTenant(t *testing.T) {
	tenantAMTC := newMTC(tenant.DefaultAITenantName, testInfraNamespace)
	tenantBMTC := newTenantBMTC()
	r, rec := newReconciler(t,
		tenantAMTC, tenantBMTC,
		newAITenant(aitenantOpts{issuer: testIssuer}),
		newTenantB(false),
		newGateway(httpsListener(testHostname)),
		newTenantBGateway(),
		newGatewayDataService(testGatewayName, testGatewayName),
		newGatewayDataService(testGatewayBName, testGatewayBName),
		dashboardService(),
		adminCredentialsSecret(),
		clusterAuthenticationObject("IntegratedOAuth"),
	)

	reconcileMTC(t, r)
	// Snapshot tenant A before tenant B reconciles: the recorder keeps only
	// the last write per object, so a tenant B object that collided with one
	// of A's would replace it and vanish from A's view below.
	appliedBefore := appliedByInstance(rec, testTenantNamespace)
	reconcileMTCIn(t, r, testTenantBNamespace)

	appliedA := appliedByInstance(rec, testTenantNamespace)
	appliedB := appliedByInstance(rec, testTenantBNamespace)
	if len(appliedA) == 0 || len(appliedB) == 0 {
		t.Fatalf("applied %d objects for tenant A and %d for tenant B", len(appliedA), len(appliedB))
	}
	for key := range appliedBefore {
		if _, ok := appliedA[key]; !ok {
			t.Errorf("tenant B's reconcile overwrote tenant A's %s", key)
		}
	}
	// OpenShift-mode tenant B additionally applies its generated credentials
	// Secret, so the counts may differ; what must hold is disjointness.
	seen := map[string]bool{}
	for key := range appliedA {
		seen[key] = true
	}
	for key := range appliedB {
		if seen[key] {
			t.Errorf("object %q applied for both tenants", key)
		}
	}
	// The second tenant's portal objects carry its own, tenant-derived names.
	for _, name := range []string{
		"Deployment/" + testInfraNamespace + "/" + tenantBNames.ProxyName,
		"HTTPRoute/" + testInfraNamespace + "/" + tenantBNames.PortalRouteName,
		"AuthPolicy/" + testInfraNamespace + "/" + tenantBNames.SessionPolicyName,
	} {
		if _, ok := appliedB[name]; !ok {
			t.Errorf("tenant B missing %s; applied: %v", name, keysOf(appliedB))
		}
	}
	// Each tenant's proxy pod template selects only that tenant's pods.
	for instance, names := range map[string]portalNames{
		testTenantNamespace:  defaultTestNames,
		testTenantBNamespace: tenantBNames,
	} {
		deployment := &appsv1.Deployment{}
		if err := r.Client.Get(context.Background(), types.NamespacedName{Namespace: testInfraNamespace, Name: names.ProxyName}, deployment); err != nil {
			t.Fatalf("get tenant Deployment %s/%s: %v", testInfraNamespace, names.ProxyName, err)
		}
		selector := deployment.Spec.Selector.MatchLabels
		if selector[LabelPortalInstance] != instance || selector["app.kubernetes.io/name"] != names.ProxyName {
			t.Errorf("Deployment %s selector %v does not scope to instance %s", names.ProxyName, selector, instance)
		}
	}
	// Both AITenants carry the portal status and condition.
	assertTenantBStatus(t, r.Client)
}

// TestTenantTeardownLeavesOtherTenantAlone tears the second tenant's portal
// down and asserts the default tenant's objects survive: cleanup is scoped by
// the per-tenant names and the instance label, so one tenant's teardown can
// never delete another's objects.
func TestTenantTeardownLeavesOtherTenantAlone(t *testing.T) {
	deploymentB := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
		Name:      tenantBNames.ProxyName,
		Namespace: testInfraNamespace,
		Labels: map[string]string{
			tenant.LabelManagedBy:       tenant.ManagedByAIGatewayController,
			"app.kubernetes.io/name":    tenantBNames.ProxyName,
			"app.kubernetes.io/part-of": "maas-consumer-portal",
			LabelPortalInstance:         testTenantBNamespace,
		},
	}}
	secretB := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
		Name:      tenantBNames.CredentialsSecretName,
		Namespace: testInfraNamespace,
		Labels: map[string]string{
			tenant.LabelManagedBy: tenant.ManagedByAIGatewayController,
			LabelPortalInstance:   testTenantBNamespace,
		},
	}}
	oauthClientB := oauthClient(tenantBNames.OAuthClientName, "s", testHostnameB, testTenantBNamespace, tenantBNames)
	tenantBMTC := newTenantBMTC()
	controllerutil.AddFinalizer(tenantBMTC, CleanupFinalizer)
	now := metav1.Now()
	tenantBMTC.SetDeletionTimestamp(&now)

	r, _ := newReconciler(t,
		newMTC(tenant.DefaultAITenantName, testInfraNamespace),
		newAITenant(aitenantOpts{issuer: testIssuer}),
		newTenantB(true),
		managedProxyDeployment(),
		adminCredentialsSecret(),
		deploymentB, secretB, &oauthClientB, tenantBMTC,
	)

	reconcileMTCIn(t, r, testTenantBNamespace)

	// Tenant B's objects are gone...
	for _, object := range []client.Object{deploymentB, secretB} {
		if err := r.Client.Get(context.Background(), client.ObjectKeyFromObject(object), object); !apierrors.IsNotFound(err) {
			t.Errorf("tenant B %s %s/%s still exists after teardown (err=%v)",
				object.GetObjectKind().GroupVersionKind().Kind, object.GetNamespace(), object.GetName(), err)
		}
	}
	if _, err := getOAuthClient(t, r.Client, tenantBNames.OAuthClientName); !apierrors.IsNotFound(err) {
		t.Errorf("tenant B OAuthClient still exists after teardown (err=%v)", err)
	}
	// ...and tenant A's are untouched.
	if err := r.Client.Get(context.Background(),
		types.NamespacedName{Namespace: testInfraNamespace, Name: AuthProxyName}, &appsv1.Deployment{}); err != nil {
		t.Errorf("tenant A auth proxy Deployment was deleted by tenant B's teardown (err=%v)", err)
	}
	if err := r.Client.Get(context.Background(),
		types.NamespacedName{Namespace: testInfraNamespace, Name: CredentialsSecretName}, &corev1.Secret{}); err != nil {
		t.Errorf("tenant A credentials Secret was deleted by tenant B's teardown (err=%v)", err)
	}
}

// appliedByInstance groups the recorder's applied objects by their portal
// instance label.
func appliedByInstance(rec *recorder, instance string) map[string]*unstructured.Unstructured {
	out := map[string]*unstructured.Unstructured{}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	for key, object := range rec.byKey {
		if object.GetLabels()[LabelPortalInstance] == instance {
			out[key] = object
		}
	}
	return out
}

func keysOf(m map[string]*unstructured.Unstructured) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

// assertTenantBStatus checks the second AITenant reports its own portal.
func assertTenantBStatus(t *testing.T, c client.Client) {
	t.Helper()
	live := tenant.NewAITenant()
	if err := c.Get(context.Background(), types.NamespacedName{Name: testTenantBName, Namespace: testAITenantNS}, live); err != nil {
		t.Fatalf("get tenant-b AITenant: %v", err)
	}
	mode, found, _ := unstructured.NestedString(live.Object, "status", "consumerPortal", "authMode")
	if !found || mode != string(ModeOpenShift) {
		t.Errorf("tenant B consumerPortal.authMode = %q (found=%t), want %q", mode, found, ModeOpenShift)
	}
	conditions, _, _ := unstructured.NestedSlice(live.Object, "status", "conditions")
	for _, condition := range conditions {
		cm, ok := condition.(map[string]any)
		if !ok || cm["type"] != ConsumerPortalProxyReadyCondition {
			continue
		}
		if cm["status"] != "False" || cm["reason"] != "NotAvailable" {
			// Applies are not persisted in the fake client, so the proxy
			// Deployment reads as missing and the portal reports
			// NotAvailable; a True here would mean tenant B's proxy
			// assessment leaked into another tenant's Deployment.
			t.Errorf("tenant B ConsumerPortalProxyReady = %v, want False/NotAvailable", cm)
		}
		return
	}
	t.Error("tenant B has no ConsumerPortalProxyReady condition")
}
