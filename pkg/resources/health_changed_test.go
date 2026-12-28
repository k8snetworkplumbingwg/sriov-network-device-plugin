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

package resources

import (
	"testing"

	pluginapi "k8s.io/kubelet/pkg/apis/deviceplugin/v1beta1"
)

func dev(id, health string) *pluginapi.Device {
	return &pluginapi.Device{ID: id, Health: health}
}

func TestHealthChanged(t *testing.T) {
	tests := []struct {
		name   string
		before map[string]*pluginapi.Device
		after  map[string]*pluginapi.Device
		want   bool
	}{
		{
			name:   "no change",
			before: map[string]*pluginapi.Device{"a": dev("a", pluginapi.Healthy)},
			after:  map[string]*pluginapi.Device{"a": dev("a", pluginapi.Healthy)},
			want:   false,
		},
		{
			name:   "device became unhealthy",
			before: map[string]*pluginapi.Device{"a": dev("a", pluginapi.Healthy)},
			after:  map[string]*pluginapi.Device{"a": dev("a", pluginapi.Unhealthy)},
			want:   true,
		},
		{
			name:   "device added",
			before: map[string]*pluginapi.Device{},
			after:  map[string]*pluginapi.Device{"a": dev("a", pluginapi.Healthy)},
			want:   true,
		},
		{
			name:   "device removed",
			before: map[string]*pluginapi.Device{"a": dev("a", pluginapi.Healthy)},
			after:  map[string]*pluginapi.Device{},
			want:   true,
		},
		{
			name:   "same count, different id",
			before: map[string]*pluginapi.Device{"a": dev("a", pluginapi.Healthy)},
			after:  map[string]*pluginapi.Device{"b": dev("b", pluginapi.Healthy)},
			want:   true,
		},
		{
			name:   "both empty",
			before: map[string]*pluginapi.Device{},
			after:  map[string]*pluginapi.Device{},
			want:   false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := healthChanged(tt.before, tt.after); got != tt.want {
				t.Errorf("healthChanged() = %v, want %v", got, tt.want)
			}
		})
	}
}
