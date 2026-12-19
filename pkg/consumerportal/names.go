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
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/opendatahub-io/ai-gateway-controller/pkg/tenant"
)

// Name bases of the portal objects that have no exported constant of their
// own. The default AITenant's objects carry them verbatim; every other tenant
// appends its tenant name (see portalNamesFor).
const (
	// sessionPolicyBase is the session AuthPolicy targeting the portal route.
	sessionPolicyBase = "maas-consumer-portal-session"
	// backendTLSRuleBase is the DestinationRule for the dashboard Service.
	backendTLSRuleBase = "maas-consumer-portal-backend-tls"
	// proxyBackendTLSRuleBase is the DestinationRule for the auth proxy.
	proxyBackendTLSRuleBase = "maas-consumer-portal-auth-proxy-backend-tls"
	// envoyFilterBase is the ExtProc bypass filter for the portal routes.
	envoyFilterBase = "maas-consumer-portal-extproc-bypass"
	// portalRouteTenantBase is the portal HTTPRoute base for non-default
	// tenants. It deliberately differs from the default tenant's
	// "maas-consumer-portal" (the "maas-consumer-portal-" prefix of the
	// derived names would let a tenant literally named "oauth2" collide with
	// the default tenant's sign-in route) and from every other base, and is
	// kept short so a 41-character AITenant name (the longest maas-controller
	// accepts) still fits untruncated: the route name stays at 59 bytes.
	portalRouteTenantBase = "maas-portal-route-"
)

// maxNameLength bounds every portal object name: Kubernetes accepts longer
// DNS-subdomain names for most objects, but 63 keeps every name a valid DNS
// label, matching how maas-controller derives its per-tenant names.
const maxNameLength = 63

// BoundedName builds a stable bounded name from supplied framing and value.
//
// It preserves a fitting name unchanged; otherwise it retains a value prefix
// and appends a digest of the complete value.
//
// Ported from maas-controller's
// pkg/platform/tenantreconcile/names.go (RHAI-149713) so the consumer portal
// derives its per-tenant names with the same algorithm and style.
//
// Parameters:
//   - prefix: text preceding the value in the generated name.
//   - value: variable text retained or hashed to distinguish the generated name.
//   - suffix: text following the value in the generated name.
//   - maxLength: maximum byte length allowed for the generated name.
//
// Returns a name no longer than maxLength when the supplied prefix and
// suffix allow it.
func BoundedName(prefix, value, suffix string, maxLength int) string {
	name := prefix + value + suffix
	if len(name) <= maxLength {
		return name
	}
	sum := sha256.Sum256([]byte(value))
	hash := hex.EncodeToString(sum[:])[:8]
	budget := maxLength - len(prefix) - len(suffix) - len(hash) - 1
	if budget < 1 {
		fallback := strings.TrimSuffix(prefix, "-") + "-" + hash + suffix
		if len(fallback) <= maxLength {
			return fallback
		}
		return strings.TrimSuffix(prefix, "-") + "-" + hash
	}
	trimmed := strings.Trim(value[:budget], "-.")
	if trimmed == "" {
		trimmed = hash
	}
	return prefix + trimmed + suffix + "-" + hash
}

// portalNames holds every object name the consumer portal uses for one
// AITenant. The default AITenant keeps the names this controller has always
// deployed; every other tenant appends its tenant name so any number of
// tenants can run side by side in their own infrastructure namespaces without
// sharing an object (RHAI-149713).
type portalNames struct {
	// ProxyName names the auth proxy Deployment, Service, ServiceAccount,
	// and NetworkPolicy, and labels the proxy pods.
	ProxyName string
	// TLSSecretName is the serving-cert Secret the proxy mounts.
	TLSSecretName string
	// CredentialsSecretName holds the OIDC-mode proxy credentials.
	CredentialsSecretName string
	// OAuthCredentialsSecretName holds the OpenShift-mode proxy credentials.
	OAuthCredentialsSecretName string
	// RedisSecretName is the well-known customer-provided Redis Secret the
	// proxy reads server-side session settings from.
	RedisSecretName string
	// PortalRouteName is the public portal HTTPRoute; the ReferenceGrant and
	// the session AuthPolicy carry the same name.
	PortalRouteName string
	// OAuthRouteName is the public sign-in HTTPRoute; the anonymous AuthPolicy
	// is derived from it.
	OAuthRouteName string
	// AnonymousPolicyName is the anonymous AuthPolicy on the sign-in route.
	AnonymousPolicyName string
	// SessionPolicyName is the session AuthPolicy on the portal route.
	SessionPolicyName string
	// BackendTLSDestinationRuleName is the DestinationRule for the dashboard
	// Service; ProxyBackendTLSDestinationRuleName the one for the proxy.
	BackendTLSDestinationRuleName      string
	ProxyBackendTLSDestinationRuleName string
	// EnvoyFilterName is the ExtProc bypass filter for the portal routes.
	EnvoyFilterName string
	// OAuthClientName is the cluster-scoped OpenShift OAuthClient of the
	// OpenShift sign-in mode.
	OAuthClientName string
}

// portalNamesFor returns the portal object names for an AITenant. An empty
// tenant name falls back to the default tenant's names: the render entrypoint
// may be exercised without a tenant, and a nameless tenant cannot exist.
//
// Non-default names put the type segment before the tenant name
// ("...-creds-<tenant>", "...-tls-<tenant>") and the portal route uses its own
// "maas-portal-route-" base, and names too long to fit are shortened behind a
// doubled separator (tenantBoundedName), so two tenants never render the same
// object of the same kind short of a digest collision. With the tenant name
// first instead, a tenant literally named "oauth" would produce "...-oauth-creds" — exactly the
// default tenant's OpenShift credentials Secret — and one named "oauth2" the
// default tenant's sign-in route.
func portalNamesFor(tenantName string) portalNames {
	if tenantName == "" || tenantName == tenant.DefaultAITenantName {
		return defaultPortalNames()
	}
	bounded := func(base string) string {
		return tenantBoundedName(base, tenantName, "")
	}
	proxy := bounded(AuthProxyName + "-")
	return portalNames{
		ProxyName:                          proxy,
		TLSSecretName:                      bounded(AuthProxyName + "-tls-"),
		CredentialsSecretName:              bounded(AuthProxyName + "-creds-"),
		OAuthCredentialsSecretName:         bounded(AuthProxyName + "-oauth-creds-"),
		RedisSecretName:                    bounded(AuthProxyName + "-redis-"),
		PortalRouteName:                    bounded(portalRouteTenantBase),
		OAuthRouteName:                     bounded(OAuthRouteName + "-"),
		AnonymousPolicyName:                tenantBoundedName(OAuthRouteName+"-", tenantName, "-anonymous"),
		SessionPolicyName:                  bounded(sessionPolicyBase + "-"),
		BackendTLSDestinationRuleName:      bounded(backendTLSRuleBase + "-"),
		ProxyBackendTLSDestinationRuleName: bounded(proxyBackendTLSRuleBase + "-"),
		EnvoyFilterName:                    bounded(envoyFilterBase + "-"),
		OAuthClientName:                    tenantBoundedName(oauthClientNamePrefix, tenantName, ""),
	}
}

// tenantBoundedName returns base + tenantName + suffix when it fits in
// maxNameLength. A longer name is shortened by BoundedName with a doubled
// separator ("<base>-<shortened tenant><suffix>-<digest>", base already
// ending in "-"), as maas-controller does for its API key cleanup CronJob. AITenant
// names are DNS labels and never start with "-", so a shortened name can never
// equal another tenant's full-length name, and two shortened names differ by
// the digest of their full tenant names.
func tenantBoundedName(base, tenantName, suffix string) string {
	if name := base + tenantName + suffix; len(name) <= maxNameLength {
		return name
	}
	return BoundedName(base+"-", tenantName, suffix, maxNameLength)
}

// defaultPortalNames returns the names the default AITenant's portal has
// always used, byte for byte: rendering the default tenant must never churn
// its objects.
func defaultPortalNames() portalNames {
	return portalNames{
		ProxyName:                          AuthProxyName,
		TLSSecretName:                      AuthProxyName + "-tls",
		CredentialsSecretName:              CredentialsSecretName,
		OAuthCredentialsSecretName:         OAuthCredentialsSecretName,
		RedisSecretName:                    RedisSecretName,
		PortalRouteName:                    PortalRouteName,
		OAuthRouteName:                     OAuthRouteName,
		AnonymousPolicyName:                OAuthRouteName + "-anonymous",
		SessionPolicyName:                  sessionPolicyBase,
		BackendTLSDestinationRuleName:      backendTLSRuleBase,
		ProxyBackendTLSDestinationRuleName: proxyBackendTLSRuleBase,
		EnvoyFilterName:                    envoyFilterBase,
		OAuthClientName:                    DefaultOAuthClientName,
	}
}

// proxyServiceFQDN is the in-cluster address of the tenant's auth proxy
// Service.
func (n portalNames) proxyServiceFQDN(namespace string) string {
	return n.ProxyName + "." + namespace + ".svc.cluster.local"
}

// proxyAuthURL is the proxy's /oauth2/auth endpoint the session AuthPolicy
// validates browser sessions against.
func (n portalNames) proxyAuthURL(namespace string) string {
	return "https://" + n.proxyServiceFQDN(namespace) + ":4180/oauth2/auth"
}

// tenantNameOf returns the AITenant name a MaasTenantConfig's tenant-name
// label carries, falling back to the default tenant when it is unset. Only a
// fallback: portalNamesForMTC prefers the owning-AITenant annotation, because
// the label is user-editable and a wrong or missing label must never point a
// teardown at another tenant's objects.
func tenantNameOf(mtc *unstructured.Unstructured) string {
	if mtc == nil {
		return tenant.DefaultAITenantName
	}
	if name := mtc.GetLabels()[tenant.LabelTenantName]; name != "" {
		return name
	}
	return tenant.DefaultAITenantName
}
