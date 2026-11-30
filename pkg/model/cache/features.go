package cache

import (
	"maps"

	pkgConfig "github.com/stperic/zzrouter/pkg/config"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
)

// FeatureState returns source-backed feature evidence. Older node reports
// and malformed values remain unknown.
func (m *CachedModel) FeatureState(name string) string {
	if m == nil {
		return "unknown"
	}
	var state string
	switch features := m.Details["features"].(type) {
	case map[string]string:
		state = features[name]
	case map[string]any:
		state, _ = features[name].(string)
	}
	switch state {
	case "present", "available", "unsupported":
		return state
	}
	return "unknown"
}

// WireEndpoints returns the node's effective endpoints, derived when the
// catalog ingested them, and whether it supplied a declaration, including an
// explicitly empty one.
func (m *CachedModel) WireEndpoints() ([]string, bool) {
	if m == nil {
		return nil, false
	}
	switch eps := m.Details["wire_endpoints"].(type) {
	case []string:
		return eps, true
	case []any:
		out := make([]string, 0, len(eps))
		for _, ep := range eps {
			s, ok := ep.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	}
	return nil, false
}

// ContextLength returns the context a running replica serves, or 0 when no
// run reports one; catalog JSON decodes it as float64.
func (m *CachedModel) ContextLength() int {
	if m == nil {
		return 0
	}
	switch tokens := m.Details["context_length"].(type) {
	case int:
		if tokens > 0 {
			return tokens
		}
	case float64:
		if tokens > 0 && tokens == float64(int(tokens)) {
			return int(tokens)
		}
	}
	return 0
}

// EnrichLocalItems expands variants before applying node-local serving policy.
// Worker evidence is published here and preserved by coordinator aggregation.
func EnrichLocalItems(items []map[string]any, cfg *pkgConfig.AppsConfig, enrich func(string, string, map[string]any) map[string]any) []map[string]any {
	models := make([]*CachedModel, 0, len(items))
	byPlace := map[string]map[string]any{}
	for _, item := range items {
		m := &CachedModel{Name: extractStringField(item, "name"), FileAlias: extractStringField(item, "file_alias"), Node: extractStringField(item, "node"), Provider: extractStringField(item, "assigned_app")}
		m.IsCloud, _ = item["is_cloud"].(bool)
		models = append(models, m)
		byPlace[metadata.ModelNameKey(m.Name)+"\x00"+m.Node+"\x00"+m.Provider] = item
	}
	for _, variant := range expandVariants(models, cfg) {
		key := metadata.ModelNameKey(variant.VariantOf) + "\x00" + variant.Node + "\x00"
		source := byPlace[key+variant.Provider]
		if source == nil {
			source = byPlace[key]
		}
		item := maps.Clone(source)
		item["name"], item["model"], item["assigned_app"] = variant.Name, variant.Name, variant.Provider
		item["variant_of"] = variant.VariantOf
		delete(item, "source_id")
		delete(item, "file_alias")
		items = append(items, item)
	}
	if enrich != nil {
		for _, item := range items {
			details, _ := item["details"].(map[string]any)
			item["details"] = enrich(extractStringField(item, "assigned_app"), extractStringField(item, "name"), details)
		}
	}
	return items
}
