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
	"fmt"

	"github.com/go-logr/logr"
	praxisv1alpha1 "github.com/praxis-proxy/gateway-controller/api/praxis/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/opendatahub-io/ai-gateway-controller/pkg/render"
)

const (
	// tenantPraxisProxyBase names the per-tenant praxis.io Proxy this
	// controller owns. Suffixed with IdentifierFor via ResourceName.
	tenantPraxisProxyBase = "tenant-praxis"

	// tenantPraxisListenerName is also the Service/container port name (≤15).
	tenantPraxisListenerName = "http"

	// tenantPraxisImage is the digest-pinned Praxis AI runtime until
	// install-time image plumbing lands. Tag equivalent:
	// ghcr.io/praxis-proxy/ai:0.15.1-experimental.
	tenantPraxisImage = "ghcr.io/praxis-proxy/ai@sha256:9fbf0e31c87e678f27291ca028b264f01b7f06f4bd4c258a2004ab85f262aa4f"
)

// PraxisProxyName is the Proxy object name for a tenant identifier.
func PraxisProxyName(tenantID string) string {
	return ResourceName(tenantPraxisProxyBase, tenantID)
}

// ensureTenantPraxisProxy creates or updates the per-tenant praxis.io Proxy
// in the tenant Gateway namespace (AITenant status.gatewayRef.namespace).
// Spec is currently a static_response until model/route wiring lands; the
// embedded praxis core reconcilers still materialize Deployment/Service from
// it. Skips (nil error) when gatewayNamespace is empty. Does not wait on
// Gateway/AITenant readiness beyond a resolvable owning AITenant (caller
// gates that).
func (r *Reconciler) ensureTenantPraxisProxy(ctx context.Context, log logr.Logger, mtc *unstructured.Unstructured, tenantID, gatewayNamespace string) error {
	if !r.EnablePraxisProxy {
		return nil
	}
	if gatewayNamespace == "" {
		log.Info("gateway namespace is not set; skipping tenant praxis Proxy")
		return nil
	}
	name := PraxisProxyName(tenantID)

	tenantConfigNS := mtc.GetNamespace()
	existing := &praxisv1alpha1.Proxy{}
	key := types.NamespacedName{Name: name, Namespace: gatewayNamespace}
	err := r.APIReader.Get(ctx, key, existing)
	switch {
	case err == nil && !isManagedTenantPraxisProxy(existing):
		return fmt.Errorf("proxy %s/%s exists but is not managed by %s; refusing to adopt", gatewayNamespace, name, ManagedByAIGatewayController)
	case err == nil && foreignTenantConfig(existing, tenantConfigNS):
		return fmt.Errorf("proxy %s/%s belongs to tenant-config %q; refusing to adopt for %q",
			gatewayNamespace, name, existing.Labels[LabelTenantConfig], tenantConfigNS)
	case err != nil && !apierrors.IsNotFound(err):
		return fmt.Errorf("get proxy %s/%s: %w", gatewayNamespace, name, err)
	}
	create := apierrors.IsNotFound(err)

	replicas := int32(1)
	spec := renderTenantPraxisProxySpec()
	spec.Replicas = &replicas
	proxy := &praxisv1alpha1.Proxy{
		TypeMeta: metav1.TypeMeta{
			APIVersion: praxisv1alpha1.GroupVersion.String(),
			Kind:       "Proxy",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: gatewayNamespace,
			Labels: map[string]string{
				LabelManagedBy:               ManagedByAIGatewayController,
				LabelTenantConfig:            tenantConfigNS,
				LabelTenantInstance:          tenantInstanceLabel(tenantID),
				"app.kubernetes.io/name":     tenantPraxisProxyBase,
				"app.kubernetes.io/instance": name,
			},
		},
		Spec: spec,
	}
	if create {
		if err := r.Client.Create(ctx, proxy); err != nil {
			return fmt.Errorf("create proxy %s/%s: %w", gatewayNamespace, name, err)
		}
	} else {
		proxy.SetResourceVersion(existing.GetResourceVersion())
		//nolint:staticcheck // no generated ApplyConfiguration for praxis.io Proxy; same as render.Apply.
		if err := r.Client.Patch(ctx, proxy, client.Apply, client.FieldOwner(render.FieldOwner), client.ForceOwnership); err != nil {
			return fmt.Errorf("apply proxy %s/%s: %w", gatewayNamespace, name, err)
		}
	}
	log.V(1).Info("ensured tenant praxis Proxy", "proxy", key.String())
	return nil
}

// deleteTenantPraxisProxy removes the controller-managed per-tenant Proxy
// from the Gateway namespace, if present. Praxis core then garbage-collects
// the owned Deployment/Service.
func (r *Reconciler) deleteTenantPraxisProxy(ctx context.Context, tenantID, gatewayNamespace string, mtc *unstructured.Unstructured) error {
	if !r.EnablePraxisProxy || mtc == nil || gatewayNamespace == "" {
		return nil
	}
	name := PraxisProxyName(tenantID)
	proxy := &praxisv1alpha1.Proxy{}
	key := types.NamespacedName{Name: name, Namespace: gatewayNamespace}
	if err := r.APIReader.Get(ctx, key, proxy); err != nil {
		if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
			return nil
		}
		return fmt.Errorf("get proxy %s for delete: %w", key, err)
	}
	if !isManagedTenantPraxisProxy(proxy) || !ownedByTenantConfig(proxy, mtc.GetNamespace()) {
		return nil
	}
	if err := client.IgnoreNotFound(r.deleteWithUIDPrecondition(ctx, proxy)); err != nil {
		return fmt.Errorf("delete proxy %s: %w", key, err)
	}
	return nil
}

func isManagedTenantPraxisProxy(proxy *praxisv1alpha1.Proxy) bool {
	return proxy != nil && proxy.Labels[LabelManagedBy] == ManagedByAIGatewayController
}

func tenantInstanceLabel(tenantID string) string {
	if tenantID == "" {
		return DefaultAITenantName
	}
	return tenantID
}

// renderTenantPraxisProxySpec returns the ProxySpec for a tenant Praxis
// dataplane. Until model/route wiring lands, the filter chain is a
// static_response so the Proxy is still a real, reconcilable object.
func renderTenantPraxisProxySpec() praxisv1alpha1.ProxySpec {
	return praxisv1alpha1.ProxySpec{
		Image: tenantPraxisImage,
		FilterChains: []praxisv1alpha1.ProxyFilterChain{{
			Name: "main",
			Filters: []praxisv1alpha1.FilterEntry{{
				Name: "hello",
				InlineFilter: &praxisv1alpha1.InlineFilter{
					Type: "static_response",
					Config: &runtime.RawExtension{
						Raw: []byte(`{"status":200,"body":"hello from tenant praxis"}`),
					},
				},
			}},
		}},
		Listeners: []praxisv1alpha1.Listener{{
			Name:         tenantPraxisListenerName,
			Port:         8080,
			FilterChains: []string{"main"},
		}},
	}
}
