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
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
)

const (
	// memoryLimitPercent is the share of the container's memory limit the Go
	// runtime may use. The rest covers memory it does not manage, such as
	// kernel buffers.
	memoryLimitPercent = 90
	// fipsBufferBytes is the size of the static buffer the entropy source of
	// the Go FIPS 140-3 module writes to. The Go memory limit does not count
	// static data.
	fipsBufferBytes = 32 << 20
	// minMemoryLimit is roughly what the controller needs on an empty cluster.
	// Below it the garbage collector would run all the time to no effect.
	minMemoryLimit = 32 << 20
)

var errNoMemoryLimit = errors.New("the container has no memory limit")

// setMemoryLimit sets the Go memory limit from the container's, so that the
// garbage collector runs before the container is killed while the caches fill.
// GOMEMLIMIT takes precedence.
//
// The Deployment does not set GOMEMLIMIT, because ai-gateway-operator keeps a
// memory limit that was changed on the cluster but restores the environment.
// A fixed value would not follow the limit.
//
// reserved is memory the process holds that the Go memory limit does not count.
func setMemoryLimit(root fs.FS, reserved int64) {
	if os.Getenv("GOMEMLIMIT") != "" {
		return
	}
	limit, err := cgroupMemoryLimit(root)
	if err != nil {
		setupLog.Info("Go memory limit not set", "reason", err.Error())
		return
	}
	limit = (limit - reserved) / 100 * memoryLimitPercent
	if limit < minMemoryLimit {
		setupLog.Info("Go memory limit not set", "reason", "the container's memory limit is too low", "bytes", limit)
		return
	}
	debug.SetMemoryLimit(limit)
	setupLog.Info("Go memory limit set from the container's memory limit", "bytes", limit)
}

// fipsMemory returns the static memory the Go FIPS 140-3 module uses. Only FIPS
// mode uses its entropy source, and v1.0.0, the first module, has none.
func fipsMemory(enabled bool, version string) int64 {
	if !enabled || version == "v1.0.0" {
		return 0
	}
	return fipsBufferBytes
}

// cgroupMemoryLimit returns the memory limit of this process's cgroup.
func cgroupMemoryLimit(root fs.FS) (int64, error) {
	groups, err := fs.ReadFile(root, "proc/self/cgroup")
	if err != nil {
		return 0, err
	}
	for line := range strings.Lines(string(groups)) {
		// hierarchy-ID:controller-list:path, where cgroup v2 lists no controllers.
		fields := strings.SplitN(strings.TrimSpace(line), ":", 3)
		if len(fields) != 3 {
			continue
		}
		mount, name := "sys/fs/cgroup", "memory.max"
		if fields[1] != "" {
			if !slices.Contains(strings.Split(fields[1], ","), "memory") {
				continue
			}
			mount, name = "sys/fs/cgroup/memory", "memory.limit_in_bytes"
		}
		// A container can see its own cgroup mounted as the root while the
		// path is still the one on the host.
		for _, group := range []string{fields[2], "/"} {
			value, err := fs.ReadFile(root, path.Join(mount, path.Join("/", group), name))
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return 0, err
			}
			return parseMemoryLimit(strings.TrimSpace(string(value)))
		}
	}
	return 0, errors.New("no memory cgroup found")
}

func parseMemoryLimit(value string) (int64, error) {
	if value == "max" {
		return 0, errNoMemoryLimit
	}
	limit, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse the container's memory limit: %w", err)
	}
	// Without a limit cgroup v1 reports the largest page-aligned value.
	if limit > math.MaxInt64/2 {
		return 0, errNoMemoryLimit
	}
	return limit, nil
}
