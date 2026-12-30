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
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ClientCacheOptions returns the cache options for the manager's client.
//
// ConfigMaps are always read from the API server. One cached read would start
// an informer holding the data of every ConfigMap in the cluster, and with a
// platform CA bundle in each namespace that alone can exceed the container's
// memory limit. For the same reason ConfigMap watches must be metadata-only.
func ClientCacheOptions() *client.CacheOptions {
	return &client.CacheOptions{
		Unstructured: true,
		DisableFor:   []client.Object{&corev1.ConfigMap{}},
	}
}
