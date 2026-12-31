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
	"reflect"
	"regexp"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/opendatahub-io/ai-gateway-controller/pkg/tenant"
)

func TestBoundedName(t *testing.T) {
	cases := map[string]struct {
		prefix, value, suffix string
		maxLength             int
		want                  string
	}{
		"fits unchanged":   {prefix: "maas-", value: "tenant-b", suffix: "", maxLength: 63, want: "maas-tenant-b"},
		"fits with suffix": {prefix: "maas-", value: "tenant-b", suffix: "-tls", maxLength: 63, want: "maas-tenant-b-tls"},
		"trimmed and keyed": {prefix: "maas-", value: "a-very-long-tenant-name-x", suffix: "",
			maxLength: 20, want: "maas-a-very-1e07b4eb"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := BoundedName(tc.prefix, tc.value, tc.suffix, tc.maxLength); got != tc.want {
				t.Errorf("BoundedName(%q, %q, %q, %d) = %q, want %q",
					tc.prefix, tc.value, tc.suffix, tc.maxLength, got, tc.want)
			}
		})
	}
	// Whatever the tenant name — a valid DNS label, as the API server
	// enforces for AITenant names — the output never exceeds the bound and
	// stays a valid DNS label (letters only, so the trim and hash keep it so).
	for _, value := range []string{"a", "tenant-a", strings.Repeat("t", 41), strings.Repeat("t", 200)} {
		for _, got := range []string{
			BoundedName("maas-consumer-portal-auth-proxy-", value, "-creds", 63),
			BoundedName("maas-consumer-portal-", value, "", 63),
			BoundedName("maas-", value, "", 63),
		} {
			if len(got) > 63 {
				t.Errorf("BoundedName(%q) = %q (%d bytes), longer than 63", value, got, len(got))
			}
			if !dnsLabelPattern.MatchString(got) {
				t.Errorf("BoundedName(%q) = %q is not a valid DNS label", value, got)
			}
		}
	}
}

// portalNameFields returns every portalNames field as name → value.
func portalNameFields(names portalNames) map[string]string {
	fields := map[string]string{}
	value := reflect.ValueOf(names)
	for i := range value.NumField() {
		fields[value.Type().Field(i).Name] = value.Field(i).String()
	}
	return fields
}

// TestDefaultPortalNamesMatchLegacyNames pins the default AITenant's names to
// the literals this controller has always deployed: rendering the default
// tenant must never rename (and so redeploy or orphan) an object.
func TestDefaultPortalNamesMatchLegacyNames(t *testing.T) {
	want := map[string]string{
		"ProxyName":                          "maas-consumer-portal-auth-proxy",
		"TLSSecretName":                      "maas-consumer-portal-auth-proxy-tls",
		"CredentialsSecretName":              "maas-consumer-portal-auth-proxy-creds",
		"OAuthCredentialsSecretName":         "maas-consumer-portal-auth-proxy-oauth-creds",
		"RedisSecretName":                    "maas-consumer-portal-auth-proxy-redis",
		"PortalRouteName":                    "maas-consumer-portal",
		"OAuthRouteName":                     "maas-consumer-portal-oauth2",
		"AnonymousPolicyName":                "maas-consumer-portal-oauth2-anonymous",
		"SessionPolicyName":                  "maas-consumer-portal-session",
		"BackendTLSDestinationRuleName":      "maas-consumer-portal-backend-tls",
		"ProxyBackendTLSDestinationRuleName": "maas-consumer-portal-auth-proxy-backend-tls",
		"EnvoyFilterName":                    "maas-consumer-portal-extproc-bypass",
		"OAuthClientName":                    "maas-consumer-portal-models-as-a-service",
	}
	got := portalNameFields(portalNamesFor(tenant.DefaultAITenantName))
	if !reflect.DeepEqual(got, want) {
		t.Errorf("portalNamesFor(default) = %v, want %v", got, want)
	}
	// The exported constants the rest of the controller uses must stay the
	// same names.
	names := portalNamesFor(tenant.DefaultAITenantName)
	if names.ProxyName != AuthProxyName || names.CredentialsSecretName != CredentialsSecretName ||
		names.OAuthCredentialsSecretName != OAuthCredentialsSecretName ||
		names.PortalRouteName != PortalRouteName || names.OAuthRouteName != OAuthRouteName ||
		names.RedisSecretName != RedisSecretName || names.OAuthClientName != DefaultOAuthClientName {
		t.Error("default portal names diverged from the package constants")
	}
}

// TestNonDefaultPortalNamesShareNothingWithDefault ensures two tenants can
// never render the same object name and fight over one object.
func TestNonDefaultPortalNamesShareNothingWithDefault(t *testing.T) {
	defaults := portalNameFields(portalNamesFor(tenant.DefaultAITenantName))
	others := portalNameFields(portalNamesFor("tenant-b"))
	for field, got := range others {
		if got == "" {
			t.Fatalf("%s is empty", field)
		}
		if got == defaults[field] {
			t.Errorf("%s collides with the default tenant's name %q", field, got)
		}
		if !strings.Contains(got, "tenant-b") {
			t.Errorf("%s = %q does not derive from the tenant name", field, got)
		}
	}
	if want := "maas-consumer-portal-tenant-b"; others["OAuthClientName"] != want {
		t.Errorf("OAuthClientName = %q, want %q", others["OAuthClientName"], want)
	}
}

// dnsLabelPattern is the Kubernetes object-name grammar the API server
// enforces for these kinds.
var dnsLabelPattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

// TestLongTenantNamesStayValid ensures a maximum-length AITenant name still
// yields object names the API server accepts: at most 63 bytes and a valid
// DNS label.
func TestLongTenantNamesStayValid(t *testing.T) {
	names := portalNameFields(portalNamesFor(strings.Repeat("t", 41)))
	if len(names) == 0 {
		t.Fatal("no portalNames fields found")
	}
	for field, got := range names {
		if len(got) > 63 {
			t.Errorf("%s = %q (%d bytes) exceeds 63", field, got, len(got))
		}
		if !dnsLabelPattern.MatchString(got) {
			t.Errorf("%s = %q is not a valid DNS label", field, got)
		}
	}
	// Two long tenants differing only in their tail must not collide: the
	// hash covers the complete tenant name even where the visible prefix is
	// truncated.
	a := portalNameFields(portalNamesFor(strings.Repeat("a", 41)))
	b := portalNameFields(portalNamesFor(strings.Repeat("b", 41)))
	for field, name := range a {
		if name == b[field] {
			t.Errorf("%s collides across two long tenants: %q", field, name)
		}
	}
}

// TestPortalNamesDerivedHelpers checks the FQDN and sign-in URL derivations.
func TestPortalNamesDerivedHelpers(t *testing.T) {
	names := portalNamesFor("tenant-b")
	if got, want := names.proxyServiceFQDN("infra-ns"), "maas-consumer-portal-auth-proxy-tenant-b.infra-ns.svc.cluster.local"; got != want {
		t.Errorf("proxyServiceFQDN = %q, want %q", got, want)
	}
	if got, want := names.proxyAuthURL("infra-ns"),
		"https://maas-consumer-portal-auth-proxy-tenant-b.infra-ns.svc.cluster.local:4180/oauth2/auth"; got != want {
		t.Errorf("proxyAuthURL = %q, want %q", got, want)
	}
}

// TestTenantNameOfFallsBackToDefault checks the MaasTenantConfig fallbacks.
func TestTenantNameOfFallsBackToDefault(t *testing.T) {
	newMTC := func(labels map[string]string) *unstructured.Unstructured {
		mtc := tenant.NewMaasTenantConfig()
		mtc.SetLabels(labels)
		return mtc
	}
	if got := tenantNameOf(nil); got != tenant.DefaultAITenantName {
		t.Errorf("tenantNameOf(nil) = %q, want %q", got, tenant.DefaultAITenantName)
	}
	if got := tenantNameOf(newMTC(nil)); got != tenant.DefaultAITenantName {
		t.Errorf("tenantNameOf(unlabeled) = %q, want %q", got, tenant.DefaultAITenantName)
	}
	if got := tenantNameOf(newMTC(map[string]string{tenant.LabelTenantName: "tenant-b"})); got != "tenant-b" {
		t.Errorf("tenantNameOf(labeled) = %q, want tenant-b", got)
	}
}

// TestPortalNamesForEmptyFallsBackToDefault pins the render-entrypoint
// fallback: Params without a tenant name render the default tenant's names.
func TestPortalNamesForEmptyFallsBackToDefault(t *testing.T) {
	if got := portalNameFields(portalNamesFor("")); !reflect.DeepEqual(got, portalNameFields(portalNamesFor(tenant.DefaultAITenantName))) {
		t.Error("portalNamesFor(\"\") differs from the default tenant's names")
	}
}

// kindGroups maps each portalNames field to the object kind-space its values
// live in: names of different kinds may be equal (a Secret and an HTTPRoute
// can share a name in one namespace), but within a kind-space every name must
// be unique across all tenants.
var kindGroups = map[string][]string{
	"secrets":          {"TLSSecretName", "CredentialsSecretName", "OAuthCredentialsSecretName", "RedisSecretName"},
	"routes":           {"PortalRouteName", "OAuthRouteName"},
	"policies":         {"AnonymousPolicyName", "SessionPolicyName"},
	"destinationrules": {"BackendTLSDestinationRuleName", "ProxyBackendTLSDestinationRuleName"},
	"envoyfilter":      {"EnvoyFilterName"},
	"oauthclient":      {"OAuthClientName"},
}

// TestPerTenantNamesNeverCollideWithinKind renders names for tenants with
// hostile names — the type segments of other objects ("oauth", "creds",
// "oauth2", "route") — and asserts no two names in the same kind-space are
// equal, across tenants and across fields.
func TestPerTenantNamesNeverCollideWithinKind(t *testing.T) {
	tenants := []string{
		tenant.DefaultAITenantName,
		"oauth", "oauth2", "creds", "a", "a-oauth", "oauth2-x",
		"route", "session", "redis", "tls", "anonymous",
		"backend-tls", "extproc-bypass", "tenant-b",
		// The adversarial pair from the review: a long name whose BoundedName
		// truncation a shorter, deliberately-named tenant could otherwise
		// mimic (sha256 of "a"*41 starts with c0f8bd4d). With the short
		// maas-portal-route- base both fit untruncated and stay distinct.
		strings.Repeat("a", 41), strings.Repeat("a", 27) + "-c0f8bd4d",
	}
	for kindSpace, fields := range kindGroups {
		seen := map[string]string{} // name -> who rendered it
		for _, tenantName := range tenants {
			values := portalNameFields(portalNamesFor(tenantName))
			for _, field := range fields {
				name := values[field]
				if name == "" {
					t.Fatalf("%s of tenant %q is empty", field, tenantName)
				}
				if other, dup := seen[name]; dup {
					t.Errorf("%s collision in %s: tenant %q and tenant %q both render %q",
						field, kindSpace, other, tenantName, name)
				}
				seen[name] = tenantName
			}
		}
	}
}

// TestShortenedNamesCannotBeMimicked covers the review's lookalike tenants:
// when a long tenant name is shortened, another tenant named exactly like the
// shortened tail ("team-payme-<digest>") must still get different names. With
// a single separator both would render "...-oauth-creds-team-payme-<digest>"
// and share one credentials Secret.
func TestShortenedNamesCannotBeMimicked(t *testing.T) {
	// Suffix-free bases, mirrored from portalNamesFor; the prefix assertion
	// below keeps this table in step with the production names.
	bases := map[string]string{
		"ProxyName":                          AuthProxyName + "-",
		"TLSSecretName":                      AuthProxyName + "-tls-",
		"CredentialsSecretName":              AuthProxyName + "-creds-",
		"OAuthCredentialsSecretName":         AuthProxyName + "-oauth-creds-",
		"RedisSecretName":                    AuthProxyName + "-redis-",
		"PortalRouteName":                    portalRouteTenantBase,
		"OAuthRouteName":                     OAuthRouteName + "-",
		"SessionPolicyName":                  sessionPolicyBase + "-",
		"BackendTLSDestinationRuleName":      backendTLSRuleBase + "-",
		"ProxyBackendTLSDestinationRuleName": proxyBackendTLSRuleBase + "-",
		"EnvoyFilterName":                    envoyFilterBase + "-",
	}
	longTenants := []string{
		"team-payments-eu-west-1",
		strings.Repeat("a", 41),
		"tenant-with-a-rather-long-descriptive-nm",
	}
	for _, long := range longTenants {
		longNames := portalNameFields(portalNamesFor(long))
		for field, base := range bases {
			if !strings.HasPrefix(longNames[field], base) {
				t.Fatalf("%s of %q = %q does not start with %q; update the table", field, long, longNames[field], base)
			}
			// The name a single-separator truncation would have produced,
			// and the tenant name that would render it untruncated.
			single := BoundedName(base, long, "", maxNameLength)
			if single == base+long {
				continue // fits untruncated: nothing to mimic
			}
			mimic := strings.TrimPrefix(single, base)
			if len(mimic) > 41 || !dnsLabelPattern.MatchString(mimic) {
				continue // not a valid AITenant name
			}
			if got := portalNameFields(portalNamesFor(mimic))[field]; got == longNames[field] {
				t.Errorf("%s: tenant %q mimics %q: both render %q", field, mimic, long, got)
			}
		}
	}
}
