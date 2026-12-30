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
	"math"
	"os"
	"runtime/debug"
	"testing"
	"testing/fstest"
)

func TestSetMemoryLimit(t *testing.T) {
	const unset = math.MaxInt64
	tests := []struct {
		name       string
		goMemLimit string
		reserved   int64
		files      map[string]string
		want       int64
	}{
		{
			name:  "cgroup v2 in a container",
			files: map[string]string{"proc/self/cgroup": "0::/\n", "sys/fs/cgroup/memory.max": "268435456\n"},
			want:  241591860,
		},
		{
			name: "cgroup v2 below the root",
			files: map[string]string{
				"proc/self/cgroup": "0::/app.slice/run.scope\n",
				"sys/fs/cgroup/app.slice/run.scope/memory.max": "104857600\n",
			},
			want: 94371840,
		},
		{
			name: "cgroup v1 with the path of the host",
			files: map[string]string{
				"proc/self/cgroup":                           "5:cpu,cpuacct:/kubepods/pod1\n4:memory:/kubepods/pod1\n0::/kubepods/pod1\n",
				"sys/fs/cgroup/memory/memory.limit_in_bytes": "104857600\n",
			},
			want: 94371840,
		},
		{
			name:  "cgroup v2 without a limit",
			files: map[string]string{"proc/self/cgroup": "0::/\n", "sys/fs/cgroup/memory.max": "max\n"},
			want:  unset,
		},
		{
			name: "cgroup v1 without a limit",
			files: map[string]string{
				"proc/self/cgroup":                           "4:memory:/\n",
				"sys/fs/cgroup/memory/memory.limit_in_bytes": "9223372036854771712\n",
			},
			want: unset,
		},
		{
			name:     "with the FIPS buffer",
			reserved: fipsBufferBytes,
			files:    map[string]string{"proc/self/cgroup": "0::/\n", "sys/fs/cgroup/memory.max": "268435456\n"},
			want:     211392900,
		},
		{
			name:     "too little left next to the FIPS buffer",
			reserved: fipsBufferBytes,
			files:    map[string]string{"proc/self/cgroup": "0::/\n", "sys/fs/cgroup/memory.max": "67108864\n"},
			want:     unset,
		},
		{
			name:     "limit below the FIPS buffer",
			reserved: fipsBufferBytes,
			files:    map[string]string{"proc/self/cgroup": "0::/\n", "sys/fs/cgroup/memory.max": "16777216\n"},
			want:     unset,
		},
		{
			name:  "malformed limit",
			files: map[string]string{"proc/self/cgroup": "0::/\n", "sys/fs/cgroup/memory.max": "lots\n"},
			want:  unset,
		},
		{
			name:  "no memory controller",
			files: map[string]string{"proc/self/cgroup": "0::/\n"},
			want:  unset,
		},
		{
			name: "no cgroups",
			want: unset,
		},
		{
			name:       "GOMEMLIMIT takes precedence",
			goMemLimit: "off",
			files:      map[string]string{"proc/self/cgroup": "0::/\n", "sys/fs/cgroup/memory.max": "104857600\n"},
			want:       unset,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Given a container with these cgroup files and no Go memory limit.
			t.Setenv("GOMEMLIMIT", tt.goMemLimit)
			previous := debug.SetMemoryLimit(unset)
			t.Cleanup(func() { debug.SetMemoryLimit(previous) })
			root := fstest.MapFS{}
			for name, content := range tt.files {
				root[name] = &fstest.MapFile{Data: []byte(content)}
			}

			// When the manager starts.
			setMemoryLimit(root, tt.reserved)

			// Then the runtime uses 90% of what the container's limit leaves.
			if got := debug.SetMemoryLimit(-1); got != tt.want {
				t.Fatalf("Go memory limit = %d, want %d", got, tt.want)
			}
		})
	}
}

// An unreadable limit must not stop the controller.
func TestSetMemoryLimitUnreadable(t *testing.T) {
	// Given a limit that cannot be read as a file.
	t.Setenv("GOMEMLIMIT", "")
	previous := debug.SetMemoryLimit(math.MaxInt64)
	t.Cleanup(func() { debug.SetMemoryLimit(previous) })
	root := fstest.MapFS{
		"proc/self/cgroup":         {Data: []byte("0::/\n")},
		"sys/fs/cgroup/memory.max": {Mode: os.ModeDir},
	}

	// When the manager starts.
	setMemoryLimit(root, 0)

	// Then the runtime keeps its default.
	if got := debug.SetMemoryLimit(-1); got != math.MaxInt64 {
		t.Fatalf("Go memory limit = %d, want none", got)
	}
}

func TestFIPSMemory(t *testing.T) {
	tests := []struct {
		name    string
		enabled bool
		version string
		want    int64
	}{
		{name: "FIPS mode", enabled: true, version: "v1.26.0", want: 32 << 20},
		{name: "FIPS mode with an unfrozen module", enabled: true, version: "latest", want: 32 << 20},
		{name: "FIPS mode with the first module", enabled: true, version: "v1.0.0"},
		{name: "no FIPS mode", version: "v1.26.0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := fipsMemory(tt.enabled, tt.version); got != tt.want {
				t.Fatalf("fipsMemory(%v, %q) = %d, want %d", tt.enabled, tt.version, got, tt.want)
			}
		})
	}
}
