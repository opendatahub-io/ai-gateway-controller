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

// Package selfmanifests_test guards the config/self kustomize trees: the
// OpenShift-only RBAC lives in rbac/ocp and only config/self/default pulls it
// in, so the XKS overlay must not regress to shipping OpenShift-only rules or
// monitoring objects.
package selfmanifests_test

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/opendatahub-io/ai-gateway-controller/pkg/render"
)

const (
	mainRoleName    = "ai-gateway-controller-role"
	ocpRoleName     = "ai-gateway-controller-ocp-role"
	metricsTLSMount = "/tmp/k8s-metrics-server/metrics-certs"
)

// openShiftRuleKeys returns one key per OpenShift-only rule a ClusterRole
// grants, normalized over apiGroups, resources, verbs and resourceNames.
func openShiftRuleKeys(role unstructured.Unstructured) []string {
	var granted []string
	rules, _, _ := unstructured.NestedSlice(role.Object, "rules")
	for _, entry := range rules {
		rule, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		groups, _, _ := unstructured.NestedStringSlice(rule, "apiGroups")
		if !containsAny(groups, "route.openshift.io", "oauth.openshift.io", "config.openshift.io") {
			continue
		}
		key := fmt.Sprintf("%v %v %v %v",
			groups,
			mustStrings(rule, "resources"),
			mustStrings(rule, "verbs"),
			mustStrings(rule, "resourceNames"))
		granted = append(granted, key)
	}
	return granted
}

func containsAny(values []string, want ...string) bool {
	for _, value := range values {
		for _, w := range want {
			if value == w {
				return true
			}
		}
	}
	return false
}

func mustStrings(rule map[string]any, field string) []string {
	values, _, _ := unstructured.NestedStringSlice(rule, field)
	if values == nil {
		values = []string{}
	}
	return values
}

func findClusterRole(t *testing.T, dir, name string) *unstructured.Unstructured {
	t.Helper()
	resources, err := render.Build(dir)
	if err != nil {
		t.Fatalf("render.Build %s: %v", dir, err)
	}
	for i := range resources {
		if resources[i].GetKind() == "ClusterRole" && resources[i].GetName() == name {
			return &resources[i]
		}
	}
	return nil
}

// The default overlay carries the OpenShift-only rules in a dedicated
// ClusterRole, and the main role has none of them.
func TestDefaultSplitsOpenShiftRBAC(t *testing.T) {
	main := findClusterRole(t, "../../config/self/default", mainRoleName)
	if main == nil {
		t.Fatalf("default is missing the main ClusterRole %s", mainRoleName)
	}
	ocp := findClusterRole(t, "../../config/self/default", ocpRoleName)
	if ocp == nil {
		t.Fatalf("default is missing the OpenShift-only ClusterRole %s", ocpRoleName)
	}
	if granted := openShiftRuleKeys(*main); len(granted) != 0 {
		t.Errorf("main ClusterRole grants OpenShift-only rules %v; they belong in %s", granted, ocpRoleName)
	}
	// The ocp role grants exactly the OpenShift-only rules the main role had
	// before the split, with their verbs and resourceName scoping intact.
	want := []string{
		"[route.openshift.io] [routes] [get list] []",
		"[oauth.openshift.io] [oauthclients] [create] []",
		"[oauth.openshift.io] [oauthclients] [get update patch delete] [maas-consumer-portal-models-as-a-service]",
		"[config.openshift.io] [authentications] [get list watch] []",
	}
	granted := openShiftRuleKeys(*ocp)
	if !reflect.DeepEqual(granted, want) {
		t.Errorf("%s grants %v, want %v", ocpRoleName, granted, want)
	}
}

// The XKS overlay deploys without the OpenShift-only RBAC and monitoring, and
// can actually start: the metrics serving cert Secret only exists on
// OpenShift, so the overlay must not mount it.
func TestXKSOverlayIsDeployableWithoutOpenShift(t *testing.T) {
	resources, err := render.Build("../../config/self/overlays/xks")
	if err != nil {
		t.Fatalf("render.Build xks: %v", err)
	}
	var sawIngressPolicy bool
	for _, resource := range resources {
		switch resource.GetKind() {
		case "ClusterRole":
			if granted := openShiftRuleKeys(resource); len(granted) != 0 {
				t.Errorf("XKS ClusterRole %s grants OpenShift-only rules %v", resource.GetName(), granted)
			}
		case "ServiceMonitor":
			t.Errorf("XKS overlay ships the ServiceMonitor %s", resource.GetName())
		case "Service":
			if resource.GetName() == "ai-gateway-controller-metrics" {
				t.Error("XKS overlay ships the metrics Service")
			}
		case "NetworkPolicy":
			// Exactly one policy: the controller's own ingress isolation,
			// allowing only kubelet health probes.
			if resource.GetName() != "ai-gateway-controller-xks-ingress" {
				t.Errorf("XKS overlay ships unexpected NetworkPolicy %s", resource.GetName())
			}
			sawIngressPolicy = true
			ingress, _, _ := unstructured.NestedSlice(resource.Object, "spec", "ingress")
			for _, entry := range ingress {
				rule, _ := entry.(map[string]any)
				ports, _, _ := unstructured.NestedSlice(rule, "ports")
				for _, p := range ports {
					port, _ := p.(map[string]any)
					if port["port"] != int64(8081) {
						t.Errorf("XKS ingress policy allows port %v, want only the health probe port 8081", port["port"])
					}
				}
			}
		case "Deployment":
			assertXKSDeployment(t, resource)
		}
	}
	if !sawIngressPolicy {
		t.Error("XKS overlay is missing the controller ingress NetworkPolicy")
	}
}

func assertXKSDeployment(t *testing.T, deployment unstructured.Unstructured) {
	t.Helper()
	containers, _, _ := unstructured.NestedSlice(deployment.Object, "spec", "template", "spec", "containers")
	if len(containers) == 0 {
		t.Fatal("XKS Deployment has no containers")
	}
	container, _ := containers[0].(map[string]any)
	args, _, _ := unstructured.NestedStringSlice(container, "args")
	hasInsecureMetrics := false
	for _, arg := range args {
		if arg == "--metrics-secure=false" {
			hasInsecureMetrics = true
		}
	}
	if !hasInsecureMetrics {
		t.Errorf("XKS Deployment args %v lack --metrics-secure=false; secure metrics need the service-ca cert", args)
	}
	mounts, _, _ := unstructured.NestedSlice(container, "volumeMounts")
	for _, m := range mounts {
		mount, _ := m.(map[string]any)
		if mount["mountPath"] == metricsTLSMount {
			t.Errorf("XKS Deployment mounts the service-ca metrics cert at %s; the Secret does not exist on xKS", metricsTLSMount)
		}
	}
	volumes, _, _ := unstructured.NestedSlice(deployment.Object, "spec", "template", "spec", "volumes")
	for _, v := range volumes {
		volume, _ := v.(map[string]any)
		if volume["name"] == "metrics-certs" {
			t.Error("XKS Deployment mounts the metrics-certs volume; the Secret does not exist on xKS")
		}
	}
}

// Kustomize cannot read an env file outside a kustomization root, so the XKS
// overlay duplicates default's params.env. An image bump that edits only one
// of the two would ship stale images on the other platform; this pins them
// together.
func TestXKSParamsEnvMatchesDefault(t *testing.T) {
	defaults := paramsSettings(t, "../../config/self/default/params.env")
	xks := paramsSettings(t, "../../config/self/overlays/xks/params.env")
	if !reflect.DeepEqual(defaults, xks) {
		t.Errorf("xks params.env %v does not match default %v", xks, defaults)
	}
}

// paramsSettings returns the key=value lines of a params.env, ignoring
// comments and blank lines.
func paramsSettings(t *testing.T, path string) map[string]string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	settings := map[string]string{}
	for _, line := range strings.Split(string(content), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, found := strings.Cut(line, "=")
		if !found {
			t.Fatalf("%s: line %q is not key=value", path, line)
		}
		settings[key] = value
	}
	return settings
}
