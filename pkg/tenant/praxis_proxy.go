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
	"maps"

	"github.com/go-logr/logr"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	praxisv1alpha1 "github.com/praxis-proxy/gateway-controller/api/praxis/v1alpha1"
)

const (
	// tenantPraxisProxyBase names the per-tenant praxis.io Proxy this
	// controller owns. Suffixed with IdentifierFor via ResourceName.
	tenantPraxisProxyBase = "tenant-praxis"

	// tenantPraxisListenerName is also the Service/container port name (≤15).
	tenantPraxisListenerName = "http"

	// tenantPraxisImage is the digest-pinned Praxis runtime until install-time
	// image plumbing lands. Matches gateway-controller
	// pkg/controller/aigateway.DefaultImage.
	tenantPraxisImage = "ghcr.io/praxis-proxy/praxis@sha256:02a5e7f8b7999516e5311cb80deb40b43dd30ef98e0a1a8c92d6d6fdd15ace2b"
)

// TenantPraxisProxyName is the Proxy object name for a tenant identifier.
func TenantPraxisProxyName(tenantID string) string {
	return ResourceName(tenantPraxisProxyBase, tenantID)
}

// ensureTenantPraxisProxy creates or updates the per-tenant praxis.io Proxy
// in the MaasTenantConfig namespace. Spec is currently a static_response
// until model/route wiring lands; the embedded praxis core reconcilers still
// materialize Deployment/Service from it. Does not wait on Gateway/AITenant
// readiness beyond a resolvable owning AITenant (caller gates that).
func (r *Reconciler) ensureTenantPraxisProxy(ctx context.Context, log logr.Logger, mtc *unstructured.Unstructured, tenantID string) error {
	name := TenantPraxisProxyName(tenantID)
	ns := mtc.GetNamespace()

	existing := &praxisv1alpha1.Proxy{}
	key := types.NamespacedName{Name: name, Namespace: ns}
	switch err := r.Client.Get(ctx, key, existing); {
	case err == nil && !isManagedTenantPraxisProxy(existing):
		return fmt.Errorf("proxy %s/%s exists but is not managed by %s; refusing to adopt", ns, name, ManagedByAIGatewayController)
	case err != nil && !apierrors.IsNotFound(err):
		return fmt.Errorf("get proxy %s/%s: %w", ns, name, err)
	}

	proxy := &praxisv1alpha1.Proxy{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
	}
	op, err := controllerutil.CreateOrUpdate(ctx, r.Client, proxy, func() error {
		if proxy.UID != "" && !isManagedTenantPraxisProxy(proxy) {
			return fmt.Errorf("proxy %s/%s is not managed by %s; refusing to adopt", ns, name, ManagedByAIGatewayController)
		}
		if proxy.Labels == nil {
			proxy.Labels = map[string]string{}
		}
		maps.Copy(proxy.Labels, map[string]string{
			LabelManagedBy:              ManagedByAIGatewayController,
			LabelTenantInstance:         tenantInstanceLabel(tenantID),
			"app.kubernetes.io/name":     tenantPraxisProxyBase,
			"app.kubernetes.io/instance": name,
		})
		replicas := int32(1)
		spec := renderTenantPraxisProxySpec()
		spec.Replicas = &replicas
		proxy.Spec = spec
		return nil
	})
	if err != nil {
		return fmt.Errorf("apply proxy %s/%s: %w", ns, name, err)
	}
	log.V(1).Info("ensured tenant praxis Proxy", "proxy", key.String(), "op", op)
	return nil
}

// deleteTenantPraxisProxy removes the controller-managed per-tenant Proxy in
// the tenant (MaasTenantConfig) namespace, if present. Praxis core then
// garbage-collects the owned Deployment/Service.
func (r *Reconciler) deleteTenantPraxisProxy(ctx context.Context, tenantID, tenantNamespace string) error {
	if tenantNamespace == "" {
		return nil
	}
	proxy := &praxisv1alpha1.Proxy{}
	key := types.NamespacedName{Name: TenantPraxisProxyName(tenantID), Namespace: tenantNamespace}
	if err := r.Client.Get(ctx, key, proxy); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("get proxy %s for delete: %w", key, err)
	}
	if !isManagedTenantPraxisProxy(proxy) {
		return nil
	}
	if err := r.Client.Delete(ctx, proxy); err != nil && !apierrors.IsNotFound(err) {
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
