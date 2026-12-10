package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/k8snetworkplumbingwg/sriov-network-device-plugin/pkg/utils"
)

const issueConfig = `{
  "resourceList": [
    {
      "resourceName": "asap2_mport_vf",
      "resourcePrefix": "nvidia.com",
      "selectors": {
        "devices": ["101e"],
        "pfNames": ["enP6p3s0np0#6-13", "enP22p3s0np0#6-13"],
        "vendors": ["15b3"]
      }
    }
  ]
}`

func TestSelectorsHaveLocalPF(t *testing.T) {
	netDir := t.TempDir() // empty: no PF interfaces present on this node

	var jsonData map[string]interface{}
	if err := json.Unmarshal([]byte(issueConfig), &jsonData); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	resourceList := jsonData["resourceList"].([]interface{})
	resource := resourceList[0].(map[string]interface{})

	// No PF with base name "enP6p3s0np0" or "enP22p3s0np0" exists on this test host,
	// so the resource's PFs should be reported as absent.
	if selectorsHaveLocalPF(resource["selectors"], netDir) {
		t.Errorf("expected no PF present on this host, got true")
	}
}

func TestSelectorsHaveLocalPF_NoPFNamesSelector(t *testing.T) {
	resource := map[string]interface{}{
		"resourceName": "some_accel",
		"selectors": map[string]interface{}{
			"vendors": []interface{}{"15b3"},
		},
	}
	if !selectorsHaveLocalPF(resource["selectors"], t.TempDir()) {
		t.Errorf("expected true when no pfNames selector is configured")
	}
}

func TestSelectorsHaveLocalPF_StripsVFRangeSuffix(t *testing.T) {
	dir := t.TempDir()
	createSriovPF(t, dir, "enP6p3s0np0")
	resource := map[string]interface{}{
		"selectors": map[string]interface{}{
			"pfNames": []interface{}{"enP6p3s0np0#6-13"},
		},
	}
	if !selectorsHaveLocalPF(resource["selectors"], dir) {
		t.Errorf("expected true when base PF name exists on host, VF-range suffix stripped")
	}
}

func TestSelectorsHaveLocalPF_SelectorListWithNoPresentPF(t *testing.T) {
	netDir := t.TempDir()

	resource := map[string]interface{}{
		"selectors": []interface{}{
			map[string]interface{}{"pfNames": []interface{}{"enP6p3s0np0#6-13"}},
			map[string]interface{}{"pfNames": []interface{}{"enP22p3s0np0#6-13"}},
		},
	}
	if selectorsHaveLocalPF(resource["selectors"], netDir) {
		t.Error("expected no PF present when every selector's PF is absent")
	}
}

func TestSelectorsHaveLocalPF_SelectorListWithPresentPF(t *testing.T) {
	dir := t.TempDir()
	createSriovPF(t, dir, "enP22p3s0np0")
	resource := map[string]interface{}{
		"selectors": []interface{}{
			map[string]interface{}{"pfNames": []interface{}{"enP6p3s0np0#6-13"}},
			map[string]interface{}{"pfNames": []interface{}{"enP22p3s0np0#6-13"}},
		},
	}
	if !selectorsHaveLocalPF(resource["selectors"], dir) {
		t.Error("expected a present PF in one selector to make the resource applicable")
	}
}

func TestSelectorsHaveLocalPF_MatchesPFNameCaseInsensitively(t *testing.T) {
	dir := t.TempDir()
	createSriovPF(t, dir, "enp6p3s0np0")
	resource := map[string]interface{}{
		"selectors": map[string]interface{}{
			"pfNames": []interface{}{"enP6p3s0np0#6-13"},
		},
	}
	if !selectorsHaveLocalPF(resource["selectors"], dir) {
		t.Error("expected PF matching to use the device plugin's case-insensitive semantics")
	}
}

func TestSelectorsHaveLocalPF_RequiresSriovPF(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "enP6p3s0np0"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	resource := map[string]interface{}{
		"selectors": map[string]interface{}{
			"pfNames": []interface{}{"enP6p3s0np0#6-13"},
		},
	}
	if selectorsHaveLocalPF(resource["selectors"], dir) {
		t.Error("expected false when matching interface is not an SR-IOV PF")
	}
}

func createSriovPF(t *testing.T, dir, name string) {
	t.Helper()
	path := filepath.Join(dir, name, "device")
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(path, "sriov_totalvfs"), []byte("8"), 0o644); err != nil {
		t.Fatalf("write sriov_totalvfs: %v", err)
	}
}

func TestRegistrationRecorded(t *testing.T) {
	sockPath := filepath.Join(t.TempDir(), "nvidia.com_fake.sock")
	if registrationRecorded(sockPath) {
		t.Error("expected false before the device plugin records the registration")
	}

	if err := os.WriteFile(utils.RegistrationMarkerPath(sockPath), nil, 0o644); err != nil {
		t.Fatalf("write registration marker: %v", err)
	}
	if !registrationRecorded(sockPath) {
		t.Error("expected true once the device plugin recorded the registration")
	}
}
