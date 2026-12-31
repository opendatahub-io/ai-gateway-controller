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

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	"github.com/opendatahub-io/ai-gateway-controller/pkg/consumerportal"
	"github.com/opendatahub-io/ai-gateway-controller/pkg/tenant"
)

const wantFallbackImage = "quay.io/opendatahub/odh-praxis-extproc@sha256:6beb7981e3d126b038e7d5a7fb52ba16fa73aebb97cd495ba274791c053e82f7"

func TestResolveExtprocImageUsesEnvVar(t *testing.T) {
	digest := "quay.io/opendatahub/odh-praxis-extproc@sha256:abc123"
	t.Setenv("RELATED_IMAGE_ODH_PRAXIS_EXTPROC_IMAGE", digest)

	got := resolveExtprocImage()
	if got != digest {
		t.Fatalf("resolveExtprocImage() = %q, want %q", got, digest)
	}
}

func TestResolveExtprocImageFallsBackToDefault(t *testing.T) {
	t.Setenv("RELATED_IMAGE_ODH_PRAXIS_EXTPROC_IMAGE", "")
	if err := os.Unsetenv("RELATED_IMAGE_ODH_PRAXIS_EXTPROC_IMAGE"); err != nil {
		t.Fatal(err)
	}

	got := resolveExtprocImage()
	if got != wantFallbackImage {
		t.Fatalf("resolveExtprocImage() = %q, want %q", got, wantFallbackImage)
	}
}

func TestResolveExtprocImageIgnoresEmptyEnvVar(t *testing.T) {
	t.Setenv("RELATED_IMAGE_ODH_PRAXIS_EXTPROC_IMAGE", "")

	got := resolveExtprocImage()
	if got != wantFallbackImage {
		t.Fatalf("resolveExtprocImage() = %q, want %q (empty env should fall back)", got, wantFallbackImage)
	}
}

func TestApplyLogDevelopmentInvalidValueWritesStderr(t *testing.T) {
	t.Setenv("LOG_DEVELOPMENT", "maybe")

	var buf bytes.Buffer
	opts := zap.Options{}
	err := applyLogDevelopment(&opts, &buf)
	if err == nil {
		t.Fatal("expected error for invalid LOG_DEVELOPMENT")
	}
	got := buf.String()
	if !strings.Contains(got, "maybe") {
		t.Fatalf("stderr %q does not mention the invalid value", got)
	}
	if !strings.Contains(got, "invalid LOG_DEVELOPMENT") {
		t.Fatalf("stderr %q does not explain the failure", got)
	}
}

func TestApplyLogDevelopmentTrue(t *testing.T) {
	t.Setenv("LOG_DEVELOPMENT", "true")

	opts := zap.Options{}
	if err := applyLogDevelopment(&opts, io.Discard); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !opts.Development {
		t.Fatal("Development = false, want true")
	}
}

func TestApplyLogDevelopmentFalse(t *testing.T) {
	t.Setenv("LOG_DEVELOPMENT", "false")

	opts := zap.Options{}
	if err := applyLogDevelopment(&opts, io.Discard); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if opts.Development {
		t.Fatal("Development = true, want false")
	}
}

func TestApplyLogDevelopmentUnsetLeavesDefault(t *testing.T) {
	t.Setenv("LOG_DEVELOPMENT", "true")
	if err := os.Unsetenv("LOG_DEVELOPMENT"); err != nil {
		t.Fatal(err)
	}

	opts := zap.Options{}
	var buf bytes.Buffer
	if err := applyLogDevelopment(&opts, &buf); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if opts.Development {
		t.Fatal("Development = true, want false when unset")
	}
	if buf.Len() != 0 {
		t.Fatalf("stderr write on unset: %q", buf.String())
	}
}

var errReadFromCache = errors.New("read from the cache")

type unusableCache struct{ client.Reader }

func (unusableCache) Get(context.Context, client.ObjectKey, client.Object, ...client.GetOption) error {
	return errReadFromCache
}

// A cached ConfigMap read starts an informer that holds the data of every
// ConfigMap in the cluster.
func TestManagerReadsConfigMapsFromTheAPIServer(t *testing.T) {
	// Given the manager's client, with a cache that fails every read.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"overlay","namespace":"tenant"}}`)
	}))
	t.Cleanup(server.Close)
	options := managerOptions(false)
	options.Client.Cache.Reader = unusableCache{}
	mapper := meta.NewDefaultRESTMapper(nil)
	mapper.Add(corev1.SchemeGroupVersion.WithKind("ConfigMap"), meta.RESTScopeNamespace)
	mapper.Add(corev1.SchemeGroupVersion.WithKind("Pod"), meta.RESTScopeNamespace)
	c, err := client.New(&rest.Config{Host: server.URL}, client.Options{Scheme: options.Scheme, Mapper: mapper, Cache: options.Client.Cache})
	if err != nil {
		t.Fatal(err)
	}
	untyped := &unstructured.Unstructured{}
	untyped.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("ConfigMap"))

	for _, configMap := range []client.Object{&corev1.ConfigMap{}, untyped} {
		// When a controller reads a ConfigMap, then the API server answers.
		if err := c.Get(t.Context(), client.ObjectKey{Namespace: "tenant", Name: "overlay"}, configMap); err != nil {
			t.Errorf("get %T: %v", configMap, err)
		}
	}
	// Kinds not in DisableFor (e.g. Pod) are still read from the cache.
	// Service/Secret/SA/Deployment are DisableFor for embedded praxis core.
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: "tenant", Name: "pod"}, &corev1.Pod{}); !errors.Is(err, errReadFromCache) {
		t.Errorf("get Pod: %v, want a cached read", err)
	}
}

func TestBuildMetricsServerOptionsSecure(t *testing.T) {
	opts := buildMetricsServerOptions(":8443", true)
	if opts.BindAddress != ":8443" {
		t.Fatalf("BindAddress = %q, want :8443", opts.BindAddress)
	}
	if !opts.SecureServing {
		t.Fatal("SecureServing = false, want true")
	}
	if opts.CertDir != metricsCertDir {
		t.Fatalf("CertDir = %q, want %q", opts.CertDir, metricsCertDir)
	}
	if opts.FilterProvider == nil {
		t.Fatal("FilterProvider is nil, want non-nil")
	}
}

func TestBuildMetricsServerOptionsInsecure(t *testing.T) {
	opts := buildMetricsServerOptions(":8080", false)
	if opts.BindAddress != ":8080" {
		t.Fatalf("BindAddress = %q, want :8080", opts.BindAddress)
	}
	if opts.SecureServing {
		t.Fatal("SecureServing = true, want false")
	}
	if opts.CertDir != "" {
		t.Fatalf("CertDir = %q, want empty", opts.CertDir)
	}
	if opts.FilterProvider != nil {
		t.Fatal("FilterProvider is set, want nil")
	}
}

// TestManagerCacheByObjectScopesDeploymentsToManagedBy verifies that with
// --enable-praxis-proxy the Deployment informer covers portal and praxis
// children, while Pods stay scoped to the auth proxy.
func TestManagerCacheByObjectScopesDeploymentsToManagedBy(t *testing.T) {
	byObject := managerCacheByObject(true)
	proxyLabels := labels.Set{"app.kubernetes.io/name": consumerportal.AuthProxyName}
	otherLabels := labels.Set{"app.kubernetes.io/name": "something-else"}
	portalDeploy := labels.Set{tenant.LabelManagedBy: tenant.ManagedByAIGatewayController}
	praxisDeploy := labels.Set{tenant.LabelManagedBy: "gateway-controller"}
	foreignDeploy := labels.Set{tenant.LabelManagedBy: "someone-else"}
	unlabeledDeploy := labels.Set{"app.kubernetes.io/name": consumerportal.AuthProxyName}

	seen := map[string]bool{}
	for object, config := range byObject {
		kind := fmt.Sprintf("%T", object)
		seen[kind] = true
		switch object.(type) {
		case *appsv1.Deployment:
			if config.Label == nil ||
				!config.Label.Matches(portalDeploy) ||
				!config.Label.Matches(praxisDeploy) ||
				config.Label.Matches(foreignDeploy) ||
				config.Label.Matches(unlabeledDeploy) {
				t.Errorf("Deployment cache selector %v, want managed-by in (ai-gateway-controller, gateway-controller)", config.Label)
			}
			if config.Transform == nil {
				t.Error("Deployment Transform is nil, want TransformStripManagedFields")
			}
		case *corev1.Pod:
			if config.Label == nil || !config.Label.Matches(proxyLabels) || config.Label.Matches(otherLabels) {
				t.Errorf("Pod cache selector %v does not scope to the auth proxy", config.Label)
			}
			if config.Transform == nil {
				t.Error("Pod Transform is nil, want TransformStripManagedFields")
			}
		case *corev1.Secret, *corev1.ServiceAccount:
			if config.Transform == nil {
				t.Errorf("%s Transform is nil", kind)
			}
		}
	}
	for _, kind := range []string{"*v1.Deployment", "*v1.Pod", "*v1.Secret", "*v1.ServiceAccount"} {
		if !seen[kind] {
			t.Errorf("missing ByObject entry for %s", kind)
		}
	}
}

func TestManagerCacheByObjectWithoutPraxisProxyKeepsPortalOnly(t *testing.T) {
	byObject := managerCacheByObject(false)
	for object := range byObject {
		if _, ok := object.(*corev1.Secret); ok {
			t.Fatal("Secret ByObject must be absent when --enable-praxis-proxy is off")
		}
	}
	portalName := labels.Set{"app.kubernetes.io/name": consumerportal.AuthProxyName}
	praxisManaged := labels.Set{tenant.LabelManagedBy: "gateway-controller"}
	for object, config := range byObject {
		if _, ok := object.(*appsv1.Deployment); !ok {
			continue
		}
		if config.Label == nil || !config.Label.Matches(portalName) || config.Label.Matches(praxisManaged) {
			t.Fatalf("Deployment selector %v, want portal name only when --enable-praxis-proxy is off", config.Label)
		}
		return
	}
	t.Fatal("missing Deployment ByObject")
}
