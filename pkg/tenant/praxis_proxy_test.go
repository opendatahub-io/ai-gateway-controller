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
	"strings"
	"testing"

	praxisv1alpha1 "github.com/praxis-proxy/gateway-controller/api/praxis/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

const testGatewayNamespace = "gateway-system"

// praxisProxyFakeClient emulates SSA Apply as Update: the fake client's
// tracker does not implement client.Apply. Create is used for the absent path.
// A non-empty ResourceVersion that does not match the live object returns Conflict.
func praxisProxyFakeClient(scheme *runtime.Scheme, objs ...client.Object) client.Client {
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).WithInterceptorFuncs(interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			if patch.Type() != types.ApplyPatchType {
				return c.Patch(ctx, obj, patch, opts...)
			}
			existing := obj.DeepCopyObject().(client.Object)
			if err := c.Get(ctx, client.ObjectKeyFromObject(obj), existing); err != nil {
				return err
			}
			if rv := obj.GetResourceVersion(); rv != "" && rv != existing.GetResourceVersion() {
				return apierrors.NewConflict(
					schema.GroupResource{Group: praxisv1alpha1.GroupVersion.Group, Resource: "proxies"},
					obj.GetName(),
					nil,
				)
			}
			obj.SetResourceVersion(existing.GetResourceVersion())
			return c.Update(ctx, obj)
		},
	}).Build()
}

func TestPraxisProxyName(t *testing.T) {
	if got := PraxisProxyName(""); got != "tenant-praxis" {
		t.Fatalf("PraxisProxyName(\"\") = %q, want tenant-praxis", got)
	}
	if got := PraxisProxyName("redteam"); got != "tenant-praxis-redteam" {
		t.Fatalf("PraxisProxyName(redteam) = %q, want tenant-praxis-redteam", got)
	}
}

func TestEnsureAndDeleteTenantPraxisProxy(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := praxisv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c := praxisProxyFakeClient(scheme)
	r := &Reconciler{Client: c, APIReader: c, EnablePraxisProxy: true}
	mtc := NewMaasTenantConfig()
	mtc.SetNamespace("tenant-ns")
	mtc.SetName(MaasTenantConfigInstanceName)

	if err := r.ensureTenantPraxisProxy(context.Background(), log.Log, mtc, "redteam", testGatewayNamespace); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	var proxy praxisv1alpha1.Proxy
	key := client.ObjectKey{Namespace: testGatewayNamespace, Name: PraxisProxyName("redteam")}
	if err := c.Get(context.Background(), key, &proxy); err != nil {
		t.Fatalf("get after ensure: %v", err)
	}
	if proxy.Labels[LabelTenantConfig] != "tenant-ns" {
		t.Fatalf("LabelTenantConfig = %q, want tenant-ns", proxy.Labels[LabelTenantConfig])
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
	// Second ensure updates via Apply pinned to the live ResourceVersion.
	if err := r.ensureTenantPraxisProxy(context.Background(), log.Log, mtc, "redteam", testGatewayNamespace); err != nil {
		t.Fatalf("ensure update: %v", err)
	}

	if err := r.deleteTenantPraxisProxy(context.Background(), "redteam", testGatewayNamespace, mtc); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := c.Get(context.Background(), key, &proxy); err == nil {
		t.Fatal("expected NotFound after delete")
	} else if client.IgnoreNotFound(err) != nil {
		t.Fatalf("get after delete: %v", err)
	}
}

func TestEnsureTenantPraxisProxySkipsWithoutGatewayNamespace(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := praxisv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c := praxisProxyFakeClient(scheme)
	r := &Reconciler{Client: c, APIReader: c, EnablePraxisProxy: true}
	mtc := NewMaasTenantConfig()
	mtc.SetNamespace("tenant-ns")

	if err := r.ensureTenantPraxisProxy(context.Background(), log.Log, mtc, "redteam", ""); err != nil {
		t.Fatalf("ensure without gateway namespace: %v", err)
	}
	var list praxisv1alpha1.ProxyList
	if err := c.List(context.Background(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 0 {
		t.Fatalf("expected no Proxy without gateway namespace, got %d", len(list.Items))
	}
}

func TestEnsureTenantPraxisProxyCreatesWhenAbsent(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := praxisv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	created, patched := false, false
	c := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, _ ...client.CreateOption) error {
			created = true
			return c.Create(ctx, obj)
		},
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			patched = true
			return c.Patch(ctx, obj, patch, opts...)
		},
	}).Build()
	r := &Reconciler{Client: c, APIReader: c, EnablePraxisProxy: true}
	mtc := NewMaasTenantConfig()
	mtc.SetNamespace("tenant-ns")
	if err := r.ensureTenantPraxisProxy(context.Background(), log.Log, mtc, "redteam", testGatewayNamespace); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	if !created {
		t.Fatal("expected Create when Proxy is absent")
	}
	if patched {
		t.Fatal("absent Proxy must not use Apply/ForceOwnership")
	}
}

func TestEnsureTenantPraxisProxyReadsLiveNotCache(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := praxisv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	// Cache lag: informer misses the live Proxy that another tenant already owns.
	live := &praxisv1alpha1.Proxy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      PraxisProxyName("redteam"),
			Namespace: testGatewayNamespace,
			Labels: map[string]string{
				LabelManagedBy:    ManagedByAIGatewayController,
				LabelTenantConfig: "victim-ns",
			},
		},
	}
	cacheClient := praxisProxyFakeClient(scheme)
	liveClient := praxisProxyFakeClient(scheme, live)
	r := &Reconciler{Client: cacheClient, APIReader: liveClient, EnablePraxisProxy: true}
	mtc := NewMaasTenantConfig()
	mtc.SetNamespace("attacker-ns")
	err := r.ensureTenantPraxisProxy(context.Background(), log.Log, mtc, "redteam", testGatewayNamespace)
	if err == nil {
		t.Fatal("expected refuse when live Proxy belongs to another tenant-config")
	}
	if !strings.Contains(err.Error(), "tenant-config") {
		t.Fatalf("error = %v, want tenant-config fence", err)
	}
	var list praxisv1alpha1.ProxyList
	if err := cacheClient.List(context.Background(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 0 {
		t.Fatalf("stale-cache path must not Create/Apply into the write client, got %d objects", len(list.Items))
	}
}

func TestEnsureTenantPraxisProxyRefusesUnmanaged(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := praxisv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	existing := &praxisv1alpha1.Proxy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      PraxisProxyName("redteam"),
			Namespace: testGatewayNamespace,
			Labels:    map[string]string{LabelManagedBy: "someone-else"},
		},
	}
	c := praxisProxyFakeClient(scheme, existing)
	r := &Reconciler{Client: c, APIReader: c, EnablePraxisProxy: true}
	mtc := NewMaasTenantConfig()
	mtc.SetNamespace("tenant-ns")
	if err := r.ensureTenantPraxisProxy(context.Background(), log.Log, mtc, "redteam", testGatewayNamespace); err == nil {
		t.Fatal("expected refuse-to-adopt error")
	}
}

func TestEnsureTenantPraxisProxyRefusesForeignTenantConfig(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := praxisv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	existing := &praxisv1alpha1.Proxy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      PraxisProxyName("redteam"),
			Namespace: testGatewayNamespace,
			Labels: map[string]string{
				LabelManagedBy:    ManagedByAIGatewayController,
				LabelTenantConfig: "victim-ns",
			},
		},
	}
	c := praxisProxyFakeClient(scheme, existing)
	r := &Reconciler{Client: c, APIReader: c, EnablePraxisProxy: true}
	mtc := NewMaasTenantConfig()
	mtc.SetNamespace("attacker-ns")
	if err := r.ensureTenantPraxisProxy(context.Background(), log.Log, mtc, "redteam", testGatewayNamespace); err == nil {
		t.Fatal("expected refuse-to-adopt for foreign tenant-config")
	}
}

func TestEnsureTenantPraxisProxyNoopWhenDisabled(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := praxisv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c := praxisProxyFakeClient(scheme)
	r := &Reconciler{Client: c, APIReader: c}
	mtc := NewMaasTenantConfig()
	mtc.SetNamespace("tenant-ns")
	if err := r.ensureTenantPraxisProxy(context.Background(), log.Log, mtc, "redteam", testGatewayNamespace); err != nil {
		t.Fatalf("ensure with flag off: %v", err)
	}
	var list praxisv1alpha1.ProxyList
	if err := c.List(context.Background(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 0 {
		t.Fatalf("expected no Proxy when EnablePraxisProxy is false, got %d", len(list.Items))
	}
}

func TestDeleteTenantPraxisProxySkipsForeignTenantConfig(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := praxisv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	existing := &praxisv1alpha1.Proxy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      PraxisProxyName("redteam"),
			Namespace: testGatewayNamespace,
			Labels: map[string]string{
				LabelManagedBy:    ManagedByAIGatewayController,
				LabelTenantConfig: "victim-ns",
			},
		},
	}
	c := praxisProxyFakeClient(scheme, existing)
	r := &Reconciler{Client: c, APIReader: c, EnablePraxisProxy: true}
	mtc := NewMaasTenantConfig()
	mtc.SetNamespace("attacker-ns")
	if err := r.deleteTenantPraxisProxy(context.Background(), "redteam", testGatewayNamespace, mtc); err != nil {
		t.Fatalf("delete: %v", err)
	}
	var proxy praxisv1alpha1.Proxy
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(existing), &proxy); err != nil {
		t.Fatalf("victim proxy should remain: %v", err)
	}
}

func TestDeleteTenantPraxisProxyIgnoresNoMatch(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := praxisv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
		Get: func(_ context.Context, _ client.WithWatch, _ client.ObjectKey, _ client.Object, _ ...client.GetOption) error {
			return &apimeta.NoKindMatchError{
				GroupKind:        praxisv1alpha1.GroupVersion.WithKind("Proxy").GroupKind(),
				SearchedVersions: []string{praxisv1alpha1.GroupVersion.Version},
			}
		},
	}).Build()
	r := &Reconciler{Client: c, APIReader: c, EnablePraxisProxy: true}
	mtc := NewMaasTenantConfig()
	mtc.SetNamespace("tenant-ns")
	if err := r.deleteTenantPraxisProxy(context.Background(), "redteam", testGatewayNamespace, mtc); err != nil {
		t.Fatalf("delete with Proxy CRD absent: %v", err)
	}
}
