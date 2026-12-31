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
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/opendatahub-io/ai-gateway-controller/pkg/render"
)

func TestShouldDeletePraxisResource(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		obj    map[string]any
		delete bool
	}{
		{
			name: "ai-gateway-controller owned via label",
			obj: map[string]any{
				"metadata": map[string]any{
					"labels": map[string]any{LabelManagedBy: ManagedByAIGatewayController},
				},
			},
			delete: true,
		},
		{
			name: "ai-gateway-controller owned",
			obj: map[string]any{
				"metadata": map[string]any{
					"managedFields": []any{map[string]any{"manager": render.FieldOwner}},
				},
			},
			delete: true,
		},
		{
			name: "maas-controller owned only",
			obj: map[string]any{
				"metadata": map[string]any{
					"managedFields": []any{map[string]any{"manager": maasControllerFieldOwner}},
				},
			},
			delete: false,
		},
		{
			name: "managed false with praxis ownership",
			obj: map[string]any{
				"metadata": map[string]any{
					"annotations":   map[string]any{AnnotationManaged: "false"},
					"managedFields": []any{map[string]any{"manager": render.FieldOwner}},
				},
			},
			delete: true,
		},
		{
			name: "managed false leftover without ownership",
			obj: map[string]any{
				"metadata": map[string]any{
					"annotations": map[string]any{AnnotationManaged: "false"},
				},
			},
			delete: true,
		},
		{
			name: "managed false does not override maas ownership",
			obj: map[string]any{
				"metadata": map[string]any{
					"annotations":   map[string]any{AnnotationManaged: "false"},
					"managedFields": []any{map[string]any{"manager": maasControllerFieldOwner}},
				},
			},
			delete: false,
		},
		{
			name:   "no managedFields",
			obj:    map[string]any{"metadata": map[string]any{}},
			delete: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			u := &unstructured.Unstructured{Object: tt.obj}
			if got := shouldDeletePraxisResource(u); got != tt.delete {
				t.Fatalf("shouldDeletePraxisResource() = %v, want %v", got, tt.delete)
			}
		})
	}
}

func TestOwnedByTenantConfig(t *testing.T) {
	t.Parallel()
	obj := &metav1.ObjectMeta{Labels: map[string]string{LabelTenantConfig: "victim-ns"}}
	if ownedByTenantConfig(obj, "attacker-ns") {
		t.Fatal("expected foreign tenant-config to fail ownedByTenantConfig")
	}
	if !ownedByTenantConfig(obj, "victim-ns") {
		t.Fatal("expected matching tenant-config to pass")
	}
	unstamped := &metav1.ObjectMeta{Labels: map[string]string{LabelManagedBy: ManagedByAIGatewayController}}
	if !ownedByTenantConfig(unstamped, "any-ns") {
		t.Fatal("unstamped legacy objects must remain deletable by their tenant")
	}
	if ownedByTenantConfig(obj, "") {
		t.Fatal("empty tenant-config namespace must not claim ownership")
	}
}

func TestForeignTenantConfig(t *testing.T) {
	t.Parallel()
	obj := &metav1.ObjectMeta{Labels: map[string]string{LabelTenantConfig: "victim-ns"}}
	if !foreignTenantConfig(obj, "attacker-ns") {
		t.Fatal("expected foreign stamp")
	}
	if foreignTenantConfig(obj, "victim-ns") {
		t.Fatal("matching stamp is not foreign")
	}
	if foreignTenantConfig(&metav1.ObjectMeta{}, "attacker-ns") {
		t.Fatal("unstamped is not foreign")
	}
}

func TestSharedAcrossTenants(t *testing.T) {
	t.Parallel()
	sharedRole := &unstructured.Unstructured{}
	sharedRole.SetKind("ClusterRole")
	sharedRole.SetName(PayloadProcessingMetricsAuthName)
	if !sharedAcrossTenants(sharedRole) {
		t.Fatal("unsuffixed ClusterRole must be shared")
	}
	sharedReader := &unstructured.Unstructured{}
	sharedReader.SetKind("ClusterRoleBinding")
	sharedReader.SetName(PayloadProcessingMetricsReaderName)
	if !sharedAcrossTenants(sharedReader) {
		t.Fatal("metrics-reader binding must be shared")
	}
	tenantBinding := &unstructured.Unstructured{}
	tenantBinding.SetKind("ClusterRoleBinding")
	tenantBinding.SetName(PayloadProcessingMetricsAuthClusterRoleBindingNameForTenant("redteam"))
	if sharedAcrossTenants(tenantBinding) {
		t.Fatal("per-tenant metrics-auth binding must not be shared")
	}
	namespaced := &unstructured.Unstructured{}
	namespaced.SetKind("Deployment")
	namespaced.SetName(PayloadProcessingDeploymentName("redteam"))
	namespaced.SetNamespace("gateway-system")
	if sharedAcrossTenants(namespaced) {
		t.Fatal("namespaced objects are never sharedAcrossTenants")
	}
}

func TestStampTenantOwnershipSkipsSharedClusterObjects(t *testing.T) {
	t.Parallel()
	resources := []unstructured.Unstructured{
		{Object: map[string]any{"kind": "ClusterRole", "metadata": map[string]any{"name": PayloadProcessingMetricsAuthName}}},
		{Object: map[string]any{
			"kind": "Deployment",
			"metadata": map[string]any{
				"name":      PayloadProcessingDeploymentName("redteam"),
				"namespace": "gateway-system",
			},
		}},
	}
	stampTenantOwnership(resources, "tenant-ns")
	if got := resources[0].GetLabels()[LabelTenantConfig]; got != "" {
		t.Fatalf("shared ClusterRole LabelTenantConfig = %q, want unset", got)
	}
	if got := resources[1].GetLabels()[LabelTenantConfig]; got != "tenant-ns" {
		t.Fatalf("Deployment LabelTenantConfig = %q, want tenant-ns", got)
	}
}
