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
	"sync"
	"testing"

	pluginapi "k8s.io/kubelet/pkg/apis/deviceplugin/v1beta1"
)

// Setting the callback while the probe reads it must not race.
// Run with -race to check.
func TestSetHealthCheckCallbackConcurrentWithRead(t *testing.T) {
	rs := &resourceServer{}
	noop := func(map[string]*pluginapi.Device) {}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 1000; i++ {
			_ = rs.SetHealthCheckCallback(noop)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 1000; i++ {
			rs.healthCheckMu.RLock()
			cb := rs.healthCheckCallback
			rs.healthCheckMu.RUnlock()
			if cb != nil {
				cb(nil)
			}
		}
	}()
	wg.Wait()
}
