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
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/log"

	praxisv1alpha1 "github.com/praxis-proxy/gateway-controller/api/praxis/v1alpha1"
)

func TestTenantPraxisProxyName(t *testing.T) {
	if got := TenantPraxisProxyName(""); got != "tenant-praxis" {
		t.Fatalf("TenantPraxisProxyName(\"\") = %q, want tenant-praxis", got)
	}
	if got := TenantPraxisProxyName("redteam"); got != "tenant-praxis-redteam" {
		t.Fatalf("TenantPraxisProxyName(redteam) = %q, want tenant-praxis-redteam", got)
	}
}

func TestEnsureAndDeleteTenantPraxisProxy(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := praxisv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).Build()
	r := &Reconciler{Client: c, APIReader: c}
	mtc := NewMaasTenantConfig()
	mtc.SetNamespace("tenant-ns")
	mtc.SetName(MaasTenantConfigInstanceName)
	if err := unstructured.SetNestedField(mtc.Object, "test-infra-ns", "status", "infraNamespace"); err != nil {
		t.Fatal(err)
	}

	if err := r.ensureTenantPraxisProxy(context.Background(), log.Log, mtc, "redteam"); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	var proxy praxisv1alpha1.Proxy
	key := client.ObjectKey{Namespace: "test-infra-ns", Name: TenantPraxisProxyName("redteam")}
	if err := c.Get(context.Background(), key, &proxy); err != nil {
		t.Fatalf("get after ensure: %v", err)
	}
	if proxy.Spec.Image != tenantPraxisImage {
		t.Fatalf("image = %q, want %q", proxy.Spec.Image, tenantPraxisImage)
	}
	if len(proxy.Spec.Listeners) != 1 || proxy.Spec.Listeners[0].Name != tenantPraxisListenerName {
		t.Fatalf("listeners = %#v, want one %q listener", proxy.Spec.Listeners, tenantPraxisListenerName)
	}
	if len(proxy.Spec.FilterChains) != 1 || len(proxy.Spec.FilterChains[0].Filters) != 1 {
		t.Fatalf("filterChains = %#v", proxy.Spec.FilterChains)
	}
	if f := proxy.Spec.FilterChains[0].Filters[0]; f.InlineFilter == nil || f.InlineFilter.Type != "static_response" {
		t.Fatalf("inline filter = %#v, want static_response", f.InlineFilter)
	}

	if err := r.deleteTenantPraxisProxy(context.Background(), "redteam", mtc); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := c.Get(context.Background(), key, &proxy); err == nil {
		t.Fatal("expected NotFound after delete")
	} else if client.IgnoreNotFound(err) != nil {
		t.Fatalf("get after delete: %v", err)
	}
}

func TestEnsureTenantPraxisProxySkipsWithoutInfraNamespace(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := praxisv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).Build()
	r := &Reconciler{Client: c, APIReader: c}
	mtc := NewMaasTenantConfig()
	mtc.SetNamespace("tenant-ns")

	if err := r.ensureTenantPraxisProxy(context.Background(), log.Log, mtc, "redteam"); err != nil {
		t.Fatalf("ensure without infra: %v", err)
	}
	var list praxisv1alpha1.ProxyList
	if err := c.List(context.Background(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 0 {
		t.Fatalf("expected no Proxy without infraNamespace, got %d", len(list.Items))
	}
}

func TestEnsureTenantPraxisProxyRefusesUnmanaged(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := praxisv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	existing := &praxisv1alpha1.Proxy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      TenantPraxisProxyName("redteam"),
			Namespace: "test-infra-ns",
			Labels:    map[string]string{LabelManagedBy: "someone-else"},
		},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(existing).Build()
	r := &Reconciler{Client: c}
	mtc := NewMaasTenantConfig()
	mtc.SetNamespace("tenant-ns")
	if err := unstructured.SetNestedField(mtc.Object, "test-infra-ns", "status", "infraNamespace"); err != nil {
		t.Fatal(err)
	}
	if err := r.ensureTenantPraxisProxy(context.Background(), log.Log, mtc, "redteam"); err == nil {
		t.Fatal("expected refuse-to-adopt error")
	}
}

