package cache

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/stperic/zzrouter/pkg/httperr"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stperic/zzrouter/pkg/utils"
)

// ReplicaSelection selects an exact physical model and optional source identity.
type ReplicaSelection struct {
	// Populate opts a pinned inference lookup into the existing catalog population.
	Populate bool
	Exact    bool
	Detail   bool
	SourceID string
}

// LookupReplicas canonicalizes aliases and variants, retaining each physical source per provider/node.
// Pins read current evidence unless inference opts into population; unpinned reads populate.
func (mc *Cache) LookupReplicas(ctx context.Context, name, provider, node, registry string, options ...ReplicaSelection) ([]*CachedModel, error) {
	selection := ReplicaSelection{}
	if len(options) > 0 {
		selection = options[0]
	}
	if node == "" || selection.Populate {
		if err := mc.ensurePopulated(ctx); err != nil {
			return nil, err
		}
	}
	replicas := mc.lookupReplicas(name, provider, node, registry, selection)
	if selection.Exact && len(replicas) == 0 && len(mc.UnavailableInventories(node, provider)) > 0 {
		return nil, httperr.Error{Status: 503, Code: string(httperr.CodeClusterUnavailable), Message: "selected model inventory is unavailable; rescan when the provider is reachable"}
	}
	for _, replica := range replicas {
		nodeUnavailable := false
		for _, failure := range mc.UnavailableInventories(replica.Node, replica.Provider) {
			if failure.Node != "" && (failure.Provider == "" || selection.Exact) {
				nodeUnavailable = true
			}
		}
		// Observed provider state is handled by provider admission, not node routing.
		if !nodeUnavailable {
			return replicas, nil
		}
	}
	if len(replicas) > 0 {
		if selection.Exact {
			return nil, httperr.Error{Status: 503, Code: string(httperr.CodeClusterUnavailable), Message: "selected model inventory is unavailable"}
		}
		return nil, fmt.Errorf("model %q is known on node %q, whose inventory is unavailable", name, replicas[0].Node)
	}
	return replicas, nil
}

func (mc *Cache) lookupReplicas(name, provider, node, registry string, options ...ReplicaSelection) []*CachedModel {
	mc.mu.RLock()
	defer mc.mu.RUnlock()
	if !mc.valid {
		return nil
	}
	// Management names are literal; inference also accepts SourceID aliases and suffixes.
	selection := ReplicaSelection{}
	if len(options) > 0 {
		selection = options[0]
	}
	var eligible []*CachedModel
	for _, model := range mc.models {
		if replicaEligible(model, provider, node, registry, selection) {
			eligible = append(eligible, model)
		}
	}
	var result []*CachedModel
	type identity struct{ node, provider, source, id, name string }
	seen := map[identity]bool{}
	for _, m := range replicaCandidates(eligible, name, selection) {
		key := identity{strings.ToLower(m.Node), strings.ToLower(m.Provider), strings.ToLower(m.SourceRepo), strings.ToLower(m.SourceID), metadata.ModelNameKey(m.Name)}
		if seen[key] {
			continue
		}
		seen[key] = true
		copy := *m
		if m.VariantOf != "" && mc.appsConfig != nil {
			if cfg, ok := mc.appsConfig().LookupApp(m.Provider); ok {
				if cfg.SameLaunch(m.Node, m.Name, cfg.WeightsOf(m.Name)) {
					copy.Model = m.VariantOf
				}
			}
		}
		result = append(result, &copy)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Provider != result[j].Provider {
			return result[i].Provider < result[j].Provider
		}
		return result[i].Node < result[j].Node
	})
	return result
}

// replicaCandidates retains every physical management match so the resolver
// can disambiguate by node and source, including two files of one repository.
func replicaCandidates(eligible []*CachedModel, name string, selection ReplicaSelection) []*CachedModel {
	var matches []*CachedModel
	if selection.Exact || selection.Detail {
		for _, m := range eligible {
			if metadata.MatchesPhysicalName(m.Name, name) || (m.FileAlias != "" && strings.EqualFold(m.FileAlias, name)) {
				matches = append(matches, m)
			}
		}
		if len(matches) > 0 || selection.Exact {
			return matches
		}
	}
	canonical, bySourceID := canonicalReplicaName(eligible, name)
	if canonical != "" {
		key := metadata.ModelNameKey(canonical)
		for _, m := range eligible {
			if metadata.ModelNameKey(m.Name) == key && (!bySourceID || strings.EqualFold(m.SourceID, name)) {
				matches = append(matches, m)
			}
		}
	}
	return matches
}

// canonicalReplicaName gives a literal name priority over legacy aliases. A
// shared file alias must identify the same weights on every eligible node.
func canonicalReplicaName(models []*CachedModel, name string) (string, bool) {
	key := metadata.ModelNameKey(name)
	var alias, source, suffix string
	ambiguous := false
	for _, model := range models {
		if metadata.ModelNameKey(model.Name) == key {
			return model.Name, false
		}
		if model.FileAlias != "" && strings.EqualFold(model.FileAlias, name) {
			ambiguous = ambiguous || (alias != "" && alias != model.Name)
			alias = model.Name
		}
		if source == "" && model.SourceID != "" && strings.EqualFold(model.SourceID, name) {
			source = model.Name
		}
		if suffix == "" && metadata.ModelNameKey(utils.FormatModelName(model.Name)) == key {
			suffix = model.Name
		}
	}
	if ambiguous {
		return "", false
	}
	if alias != "" {
		return alias, false
	}
	if source != "" {
		return source, true
	}
	return suffix, false
}

// replicaEligible applies the exact source/provider/node constraints before canonicalization.
func replicaEligible(m *CachedModel, provider, node, registry string, selection ReplicaSelection) bool {
	return (selection.Exact || !m.Incomplete) && (provider == "" || strings.EqualFold(provider, m.Provider)) && (node == "" || strings.EqualFold(node, m.Node)) && (registry == "" || strings.EqualFold(registry, m.SourceRepo)) && (selection.SourceID == "" || strings.EqualFold(selection.SourceID, m.SourceID))
}
