package version

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCheckClusterProtocol(t *testing.T) {
	tests := []struct {
		name        string
		localProto  int
		localMin    int
		remoteProto int
		wantErr     bool
		errContains string
	}{
		{
			name:        "exact match accepted",
			localProto:  1,
			localMin:    1,
			remoteProto: 1,
			wantErr:     false,
		},
		{
			name:        "peer within window accepted",
			localProto:  3,
			localMin:    1,
			remoteProto: 2,
			wantErr:     false,
		},
		{
			name:        "peer at floor accepted",
			localProto:  3,
			localMin:    2,
			remoteProto: 2,
			wantErr:     false,
		},
		{
			name:        "peer at ceiling accepted",
			localProto:  3,
			localMin:    1,
			remoteProto: 3,
			wantErr:     false,
		},
		{
			name:        "peer below floor rejected",
			localProto:  2,
			localMin:    2,
			remoteProto: 1,
			wantErr:     true,
			errContains: "upgrade the peer",
		},
		{
			name:        "peer above ceiling rejected",
			localProto:  1,
			localMin:    1,
			remoteProto: 2,
			wantErr:     true,
			errContains: "upgrade the coordinator",
		},
		{
			name:        "zero remote rejected",
			localProto:  1,
			localMin:    1,
			remoteProto: 0,
			wantErr:     true,
			errContains: "pre-protocol build",
		},
		{
			name:        "negative remote rejected as below floor",
			localProto:  2,
			localMin:    1,
			remoteProto: -1,
			wantErr:     true,
			errContains: "upgrade the peer",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckClusterProtocol(tc.localProto, tc.localMin, tc.remoteProto)
			if tc.wantErr && err == nil {
				t.Fatalf("expected error, got nil")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.errContains != "" && !strings.Contains(err.Error(), tc.errContains) {
				t.Fatalf("error %q missing substring %q", err.Error(), tc.errContains)
			}
		})
	}
}

func TestClusterProtocolConstants(t *testing.T) {
	if ClusterProtocolVersion < 1 {
		t.Errorf("ClusterProtocolVersion must be >= 1, got %d", ClusterProtocolVersion)
	}
	if MinClusterProtocolVersion < 1 {
		t.Errorf("MinClusterProtocolVersion must be >= 1, got %d", MinClusterProtocolVersion)
	}
	if MinClusterProtocolVersion > ClusterProtocolVersion {
		t.Errorf("MinClusterProtocolVersion (%d) cannot exceed ClusterProtocolVersion (%d)",
			MinClusterProtocolVersion, ClusterProtocolVersion)
	}
}

func TestVersionInfoCarriesProtocol(t *testing.T) {
	info := GetCurrentVersionInfo(ServiceTypeHost, []string{"cluster"})
	if info.ClusterProtocol != ClusterProtocolVersion {
		t.Errorf("ClusterProtocol = %d, want %d", info.ClusterProtocol, ClusterProtocolVersion)
	}
	if info.MinClusterProtocol != MinClusterProtocolVersion {
		t.Errorf("MinClusterProtocol = %d, want %d", info.MinClusterProtocol, MinClusterProtocolVersion)
	}
}

// Round-trip the JSON tags to catch silent typos like `cluster-protocol` or
// a missing field — operators and peers parse these exact names.
func TestVersionInfoProtocolJSONTags(t *testing.T) {
	info := GetCurrentVersionInfo(ServiceTypeHost, []string{"cluster"})
	info.ClusterProtocol = 7
	info.MinClusterProtocol = 3

	raw, err := json.Marshal(info)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	s := string(raw)
	if !strings.Contains(s, `"cluster_protocol":7`) {
		t.Errorf("missing cluster_protocol=7 in JSON: %s", s)
	}
	if !strings.Contains(s, `"min_cluster_protocol":3`) {
		t.Errorf("missing min_cluster_protocol=3 in JSON: %s", s)
	}

	var decoded VersionInfo
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if decoded.ClusterProtocol != 7 || decoded.MinClusterProtocol != 3 {
		t.Errorf("round-trip lost protocol fields: got %+v", decoded)
	}
}

func TestLocalProtocolWindow(t *testing.T) {
	w := LocalProtocolWindow()
	if w.Min != MinClusterProtocolVersion || w.Max != ClusterProtocolVersion {
		t.Errorf("LocalProtocolWindow = %+v, want {Min:%d Max:%d}",
			w, MinClusterProtocolVersion, ClusterProtocolVersion)
	}
	if err := w.Check(ClusterProtocolVersion); err != nil {
		t.Errorf("local window should accept local version: %v", err)
	}
	if err := w.Check(0); err == nil {
		t.Errorf("local window must reject zero")
	}
}

func TestLocalProtocolWindowRejectsOutsidePeers(t *testing.T) {
	w := LocalProtocolWindow()
	for _, remote := range []int{0, w.Min - 1, w.Max + 1} {
		if err := w.Check(remote); err == nil {
			t.Errorf("protocol %d admitted by window %+v", remote, w)
		}
	}
	if err := (ProtocolWindow{Min: w.Max - 1, Max: w.Max - 1}).Check(w.Max); err == nil {
		t.Fatal("an older coordinator admitted a newer worker")
	}
}

func TestStallTimeoutProtocolCutover(t *testing.T) {
	if ClusterProtocolVersion < 3 || MinClusterProtocolVersion < 3 {
		t.Fatalf("stall_timeout requires at least protocol 3/3, got %d/%d", ClusterProtocolVersion, MinClusterProtocolVersion)
	}
	if err := LocalProtocolWindow().Check(2); err == nil {
		t.Fatal("protocol 2 worker admitted despite rejecting stall_timeout")
	}
}

func TestModelDetailProtocolCutoverContract(t *testing.T) {
	if ClusterProtocolVersion < 4 || MinClusterProtocolVersion < 4 {
		t.Fatalf("selected model detail requires protocol 4/4, got %d/%d", ClusterProtocolVersion, MinClusterProtocolVersion)
	}
	if err := LocalProtocolWindow().Check(3); err == nil {
		t.Fatal("protocol 3 worker admitted despite ignoring model detail identity and compaction")
	}
}

func TestModelDeletionProtocolCutoverContract(t *testing.T) {
	if ClusterProtocolVersion < 5 || MinClusterProtocolVersion < 5 {
		t.Fatalf("guarded deletion requires protocol 5/5, got %d/%d", ClusterProtocolVersion, MinClusterProtocolVersion)
	}
	if err := LocalProtocolWindow().Check(4); err == nil {
		t.Fatal("old worker admitted without physical deletion ownership")
	}
}

func TestRunSettingsProtocolCutoverContract(t *testing.T) {
	if ClusterProtocolVersion < 6 || MinClusterProtocolVersion < 6 {
		t.Fatalf("tier run settings require protocol 6/6, got %d/%d", ClusterProtocolVersion, MinClusterProtocolVersion)
	}
	if err := LocalProtocolWindow().Check(5); err == nil {
		t.Fatal("old worker admitted without tier settings or reserved argv handling")
	}
	if err := LocalProtocolWindow().Check(ClusterProtocolVersion); err != nil {
		t.Fatal(err)
	}
}

func TestDeploymentLifecycleProtocolCutoverContract(t *testing.T) {
	if ClusterProtocolVersion < 7 || MinClusterProtocolVersion < 7 {
		t.Fatalf("observable placement requires protocol 7/7, got %d/%d", ClusterProtocolVersion, MinClusterProtocolVersion)
	}
	if err := LocalProtocolWindow().Check(6); err == nil {
		t.Fatal("old worker admitted without observable placement acceptance")
	}
}

func TestNodeScopedRunsProtocolCutoverContract(t *testing.T) {
	if ClusterProtocolVersion < 8 || MinClusterProtocolVersion < 8 {
		t.Fatalf("node-scoped runs require protocol 8/8, got %d/%d", ClusterProtocolVersion, MinClusterProtocolVersion)
	}
	if err := LocalProtocolWindow().Check(7); err == nil {
		t.Fatal("old worker admitted that refuses run_scope, activity probes and reserve_mib")
	}
	if err := LocalProtocolWindow().Check(ClusterProtocolVersion); err != nil {
		t.Fatal(err)
	}
}

func TestProviderModelStoreProtocolCutoverContract(t *testing.T) {
	if ClusterProtocolVersion < 9 || MinClusterProtocolVersion < 9 {
		t.Fatalf("provider model stores require protocol 9/9, got %d/%d", ClusterProtocolVersion, MinClusterProtocolVersion)
	}
	if err := LocalProtocolWindow().Check(8); err == nil {
		t.Fatal("old worker admitted despite rejecting provider data and model-store declarations")
	}
	if err := LocalProtocolWindow().Check(ClusterProtocolVersion); err != nil {
		t.Fatal(err)
	}
}

func TestSourceInstallProtocolCutoverContract(t *testing.T) {
	if ClusterProtocolVersion < 10 || MinClusterProtocolVersion < 10 {
		t.Fatalf("source recipes require protocol 10/10, got %d/%d", ClusterProtocolVersion, MinClusterProtocolVersion)
	}
	if err := LocalProtocolWindow().Check(9); err == nil {
		t.Fatal("old worker admitted despite rejecting source recipe declarations")
	}
	if err := LocalProtocolWindow().Check(ClusterProtocolVersion); err != nil {
		t.Fatal(err)
	}
}

func TestEndpointFeaturesProtocolCutoverContract(t *testing.T) {
	if ClusterProtocolVersion < 11 || MinClusterProtocolVersion < 11 {
		t.Fatalf("endpoint features require protocol 11/11, got %d/%d", ClusterProtocolVersion, MinClusterProtocolVersion)
	}
	if err := LocalProtocolWindow().Check(10); err == nil {
		t.Fatal("old worker admitted despite rejecting endpoint features and feature health checks")
	}
	if err := LocalProtocolWindow().Check(ClusterProtocolVersion); err != nil {
		t.Fatal(err)
	}
}

func TestToolsProtocolCutover(t *testing.T) {
	window := LocalProtocolWindow()
	if window.Min < 12 || window.Max < window.Min {
		t.Fatalf("tools declarations require at least the tools cutover, got %+v", window)
	}
	if err := window.Check(11); err == nil {
		t.Fatal("protocol 11 strict loader must not receive tools declarations")
	}
	if err := window.Check(window.Min); err != nil {
		t.Fatal(err)
	}
}

// Protocol 15 closes the 13-14 rolling window: a protocol 14 strict loader
// rejects a node's enable choice, so every peer upgrades together.
func TestPerNodeEnableProtocolCutover(t *testing.T) {
	window := LocalProtocolWindow()
	if window.Min < 15 {
		t.Fatalf("per-node enable choices require the protocol 15 cutover, got %+v", window)
	}
	if err := window.Check(14); err == nil {
		t.Fatal("protocol 14 strict loader must not receive per-node enable choices")
	}
	if err := window.Check(window.Min); err != nil {
		t.Fatal(err)
	}
}

func TestExplainableAssessmentProtocolCutover(t *testing.T) {
	window := LocalProtocolWindow()
	if window.Max < 14 || window.Min < 13 {
		t.Fatalf("explainable assessments require the new rolling window: %+v", window)
	}
	if err := window.Check(12); err == nil {
		t.Fatal("protocol 12 must upgrade before rejoining")
	}
	if err := window.Check(window.Min); err != nil {
		t.Fatal(err)
	}
}

func TestArchitectureProtocolWindow(t *testing.T) {
	window := LocalProtocolWindow()
	if window.Min != MinClusterProtocolVersion || window.Max != ClusterProtocolVersion {
		t.Fatalf("architecture contract needs the local protocol window, got %+v", window)
	}
	if err := window.Check(ClusterProtocolVersion); err != nil {
		t.Fatal(err)
	}
	if err := window.Check(MinClusterProtocolVersion - 1); err == nil {
		t.Fatal("the preceding protocol cannot accept architecture declarations")
	}
}

func TestCoordinatorInitiationProtocolCutover(t *testing.T) {
	window := ProtocolWindow{Min: 19, Max: 19}
	if err := window.Check(19); err != nil {
		t.Fatalf("coordinator-initiated peer rejected: %v", err)
	}
	for _, peer := range []int{18, 20} {
		if err := window.Check(peer); err == nil {
			t.Errorf("peer protocol %d must be refused by the coordinator-initiation cutover", peer)
		}
	}
}

func TestPlatformIndexesRequireProtocol20(t *testing.T) {
	window := LocalProtocolWindow()
	if window.Min < 20 {
		t.Fatal("platform indexes require strict-loader protocol 20 or later")
	}
	if err := window.Check(19); err == nil {
		t.Fatal("protocol 19 cannot decode platform index declarations")
	}
	if err := window.Check(window.Max); err != nil {
		t.Fatal(err)
	}
}

func TestPlatformRecipesRequireProtocol21(t *testing.T) {
	window := LocalProtocolWindow()
	if window.Min < 21 {
		t.Fatal("platform recipes and MPS checks require strict-loader protocol 21 or later")
	}
	if err := window.Check(20); err == nil {
		t.Fatal("protocol 20 cannot decode platform recipe and GPU vendor declarations")
	}
	if err := window.Check(window.Max); err != nil {
		t.Fatal(err)
	}
}

func TestProviderBindingRequiresUpgradedWorkers(t *testing.T) {
	if ClusterProtocolVersion < 23 || MinClusterProtocolVersion < 23 {
		t.Fatalf("trusted provider binding requires protocol 23/23, got %d/%d", ClusterProtocolVersion, MinClusterProtocolVersion)
	}
	if err := LocalProtocolWindow().Check(22); err == nil {
		t.Fatal("protocol-22 workers can reinterpret a trusted provider binding")
	}
}

func TestDiscoveryProtocolRequiresExactModelIdentity(t *testing.T) {
	window := LocalProtocolWindow()
	if window.Min != 28 || window.Max != 28 {
		t.Fatalf("GGUF identity protocol window = %+v, want 28 through 28", window)
	}
	for _, older := range []int{26, 27} {
		if err := window.Check(older); err == nil {
			t.Fatalf("accepted peer on protocol %d without exact GGUF model identity", older)
		}
	}
	if err := window.Check(28); err != nil {
		t.Fatalf("protocol 28 rejected: %v", err)
	}
}
