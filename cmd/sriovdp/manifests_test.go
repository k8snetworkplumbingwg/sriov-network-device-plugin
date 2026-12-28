// Copyright 2026 Intel Corp. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"
)

// documented values, from the table in docs/health_checks.md
var documentedProbes = map[string]struct {
	initialDelay int32
	period       int32
	timeout      int32
	threshold    int32
}{
	"startupProbe":   {initialDelay: 0, period: 5, timeout: 2, threshold: 30},
	"livenessProbe":  {initialDelay: 10, period: 10, timeout: 2, threshold: 3},
	"readinessProbe": {initialDelay: 30, period: 30, timeout: 2, threshold: 3},
}

// loadDaemonSet decodes the DaemonSet document from a multi-document manifest.
func loadDaemonSet(t *testing.T, path string) *appsv1.DaemonSet {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)

	for _, doc := range bytes.Split(data, []byte("\n---")) {
		var meta struct {
			Kind string `json:"kind"`
		}
		require.NoError(t, yaml.Unmarshal(doc, &meta))
		if meta.Kind != "DaemonSet" {
			continue
		}
		var ds appsv1.DaemonSet
		require.NoError(t, yaml.UnmarshalStrict(doc, &ds))
		return &ds
	}
	t.Fatalf("no DaemonSet found in %s", path)
	return nil
}

func probeOf(c corev1.Container, name string) *corev1.Probe {
	switch name {
	case "startupProbe":
		return c.StartupProbe
	case "livenessProbe":
		return c.LivenessProbe
	case "readinessProbe":
		return c.ReadinessProbe
	}
	return nil
}

func TestDaemonSetProbesMatchDocs(t *testing.T) {
	manifests := []string{
		filepath.Join("..", "..", "deployments", "sriovdp-daemonset.yaml"),
		filepath.Join("..", "..", "deployments", "cdi", "sriovdp-daemonset.yaml"),
	}
	for _, path := range manifests {
		t.Run(filepath.Base(filepath.Dir(path))+"/"+filepath.Base(path), func(t *testing.T) {
			ds := loadDaemonSet(t, path)
			require.NotEmpty(t, ds.Spec.Template.Spec.Containers)
			c := ds.Spec.Template.Spec.Containers[0]

			for name, want := range documentedProbes {
				p := probeOf(c, name)
				require.NotNil(t, p, "probe %s missing", name)
				assert.Equal(t, want.initialDelay, p.InitialDelaySeconds, "%s initialDelaySeconds", name)
				assert.Equal(t, want.period, p.PeriodSeconds, "%s periodSeconds", name)
				assert.Equal(t, want.timeout, p.TimeoutSeconds, "%s timeoutSeconds", name)
				assert.Equal(t, want.threshold, p.FailureThreshold, "%s failureThreshold", name)
			}
		})
	}
}
