package server

import (
	"encoding/json"
	"testing"

	pkgConfig "github.com/stperic/zzrouter/pkg/config"
	"github.com/stperic/zzrouter/pkg/model/cache"
	modelgroup "github.com/stperic/zzrouter/pkg/model/group"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestToolsCapabilityStates(t *testing.T) {
	apps := fakeApps(t)
	adapter := NewOpenAIAdapter(func() *pkgConfig.AppsConfig { return apps })
	for _, provider := range []string{"vllm", "ollama", "llamacpp", "mlx", "absent"} {
		for _, state := range []string{"present", "available", "unsupported", "unknown", "", "malformed"} {
			t.Run(provider+"/"+state, func(t *testing.T) {
				m := &cache.CachedModel{Name: "tool-capable-vision", Provider: provider, Details: map[string]any{"features": map[string]string{"tools": state}}}
				entry := adapter.ListEntry(m).(OpenAIModelObject)
				raw, err := json.Marshal(entry)
				require.NoError(t, err)
				var wire struct {
					Capabilities map[string]any `json:"capabilities"`
					ZZRouter     map[string]any `json:"zzrouter"`
				}
				require.NoError(t, json.Unmarshal(raw, &wire))
				assert.Equal(t, state == "present", wire.Capabilities["tools"])
				assert.Equal(t, m.FeatureState("tools"), wire.ZZRouter["tools_state"])
			})
		}
	}
}

func TestRouteToolsUseTheSelectedProvider(t *testing.T) {
	cfg := fakeApps(t)
	get := func() *pkgConfig.AppsConfig { return cfg }
	h := &OpenAIModelHandlers{adapter: NewOpenAIAdapter(get), appsConfig: get}
	for _, cloud := range []bool{false, true} {
		models := []*cache.CachedModel{
			{Name: "same", SourceID: "org/same", Node: "worker", Provider: "vllm", IsCloud: cloud, Details: map[string]any{"features": map[string]string{"tools": "unsupported"}}},
			{Name: "same", SourceID: "org/same", Node: "worker", Provider: "mlx", IsCloud: cloud, Details: map[string]any{"features": map[string]string{"tools": "present"}}},
		}
		for range 2 {
			index := h.catalogIndex(nil, models)
			for _, id := range []string{"same", "org/same"} {
				for provider, want := range map[string]string{"mlx": "present", "vllm": "unsupported", "missing": "unknown"} {
					got := describeGroup("route", 1, []modelgroup.Replica{{Model: id, Node: "worker", App: provider}}, index, "local")
					require.Equal(t, want, got.ZZRouter.ToolsState, "%s via %s", id, provider)
					require.Equal(t, want == "present", got.Capabilities != nil && got.Capabilities.Tools)
				}
			}
			models[0], models[1] = models[1], models[0]
		}
	}
}

func TestReportedToolSupportPrecedesNameHeuristics(t *testing.T) {
	cfg := fakeApps(t)
	adapter := NewOpenAIAdapter(func() *pkgConfig.AppsConfig { return cfg })
	for _, state := range []string{"present", "available", "unknown"} {
		m := &cache.CachedModel{Name: "rerank-helper", Provider: "vllm", Details: map[string]any{"features": map[string]string{"tools": state}}}
		entry := adapter.ListEntry(m).(OpenAIModelObject)
		require.Equal(t, state, entry.ZZRouter.ToolsState)
		require.Equal(t, state == "present", entry.Capabilities.Tools)
		if state != "unknown" {
			require.True(t, entry.Capabilities.Chat)
		}
	}
}

func TestToolsGroupState(t *testing.T) {
	for _, tc := range []struct{ a, b, want string }{
		{"present", "present", "present"},
		{"present", "available", "available"},
		{"available", "unknown", "unknown"},
		{"available", "unsupported", "unsupported"},
		{"unknown", "unsupported", "unsupported"},
		{"present", "", "unknown"},
		{"", "", "unknown"},
	} {
		t.Run(tc.a+"/"+tc.b, func(t *testing.T) {
			entries := make(map[routeModelKey]OpenAIModelObject)
			for name, state := range map[string]string{"a": tc.a, "b": tc.b} {
				if state != "" {
					entries[routeModelKey{id: name}] = OpenAIModelObject{Capabilities: &OpenAIModelCapabilities{Chat: true, Tools: state == "present"},
						ZZRouter: &OpenAIZZRouterVendor{ToolsState: state}}
				}
			}
			for _, replicas := range [][]modelgroup.Replica{{{Model: "a"}, {Model: "b"}}, {{Model: "b"}, {Model: "a"}}} {
				got := describeGroup("route", 1, replicas, entries, "local")
				require.NotNil(t, got.ZZRouter)
				assert.Equal(t, tc.want, got.ZZRouter.ToolsState)
				if got.Capabilities != nil {
					assert.Equal(t, tc.want == "present", got.Capabilities.Tools)
				}
			}
		})
	}
}

func TestToolsGroupUnknownReplica(t *testing.T) {
	present := OpenAIModelObject{Capabilities: &OpenAIModelCapabilities{Tools: true, Chat: true}}
	for _, unknown := range []OpenAIModelObject{{}, {Capabilities: &OpenAIModelCapabilities{Chat: true}}} {
		for _, reverse := range []bool{false, true} {
			replicas := []modelgroup.Replica{{Model: "present"}, {Model: "unknown"}, {Model: "missing"}}
			if reverse {
				replicas[0], replicas[2] = replicas[2], replicas[0]
			}
			got := describeGroup("route", 1, replicas, map[routeModelKey]OpenAIModelObject{{id: "present"}: present, {id: "unknown"}: unknown}, "local")
			require.NotNil(t, got.Capabilities)
			assert.False(t, got.Capabilities.Tools)
			assert.True(t, got.Capabilities.Chat)
		}
	}
}

func TestGroupMissingReplicaPreservesKnownCapabilities(t *testing.T) {
	known := OpenAIModelCapabilities{Chat: true, Stream: true, Completions: true, JSONMode: true, Embeddings: true, Rerank: true, Tools: true, Vision: true, MaxContextTokens: 8192}
	original := known
	other := known
	other.Rerank = false
	for _, missingFirst := range []bool{false, true} {
		for _, catalogued := range []bool{false, true} {
			replicas := []modelgroup.Replica{{Model: "known"}, {Model: "other"}, {Model: "missing"}}
			if missingFirst {
				replicas[0], replicas[2] = replicas[2], replicas[0]
			}
			byID := map[routeModelKey]OpenAIModelObject{
				{id: "known"}: {Capabilities: &known, Endpoints: []string{"chat", "completions"}},
				{id: "other"}: {Capabilities: &other, Endpoints: []string{"chat"}},
			}
			if catalogued {
				byID[routeModelKey{id: "missing"}] = OpenAIModelObject{} // Catalog entry without capabilities.
			}
			got := describeGroup("group", 1, replicas, byID, "local")
			want := other
			want.Tools, want.Vision, want.MaxContextTokens = false, false, 0
			assert.Equal(t, &want, got.Capabilities)
			assert.Equal(t, []string{"chat"}, got.Endpoints)
			assert.Equal(t, original, known, "catalog capabilities remain unchanged")
		}
	}
}

func TestToolsCloudExternalEvidenceContract(t *testing.T) {
	for _, cloud := range []bool{false, true} {
		m := &cache.CachedModel{Name: "tool-capable", Provider: "ollama", IsCloud: cloud}
		assert.False(t, deriveCapabilities(m, fakeApps(t)).Tools)
		m.Details = map[string]any{"features": map[string]string{"tools": "present"}}
		assert.True(t, deriveCapabilities(m, fakeApps(t)).Tools)
	}
}
