package resolver

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/stperic/zzrouter/pkg/httperr"
	"github.com/stperic/zzrouter/pkg/model/cache"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
)

// Default resolves direct model references from the catalog's replicas.
type Default struct{ cfg DefaultConfig }

// DefaultConfig supplies catalog and node identity without owning either.
type DefaultConfig struct {
	Replicas    func(context.Context, string, string, string, string, ...cache.ReplicaSelection) ([]*cache.CachedModel, error)
	Parse       func(string) (name, provider, node string)
	Nodename    func() string
	IsLocalNode func(string) bool
	CanRoute    func() bool
	// WarmLocalIdentity reads the local run for a canonical identity.
	WarmLocalIdentity func(model, provider string) (servingModel, servingProvider string, found bool)
}

// NewDefault returns a replica-aware direct-name resolver.
func NewDefault(cfg DefaultConfig) *Default { return &Default{cfg: cfg} }

// Resolve prefers local replicas, then a unique remote node; explicit hints bypass selection.
func (r *Default) Resolve(ctx context.Context, ref Reference) (*Resolved, error) {
	modelName, nodeHint := ref.Model, ref.Node
	name, provider, embedded := r.cfg.Parse(modelName)
	// A registry selector addresses literal catalog names/source ids, not provider-qualified grammar.
	if ref.Registry != "" {
		name, provider, embedded = modelName, ref.Provider, ""
	}
	// A trusted worker-hop binding must not be reinterpreted by model grammar.
	if provider != "" && ref.Provider != "" && !strings.EqualFold(provider, ref.Provider) {
		return nil, httperr.Error{Status: http.StatusBadRequest, Type: "invalid_request_error", Code: "model_provider_conflict", Message: "The model provider qualifier conflicts with the selected provider"}
	}
	if provider == "" {
		provider = ref.Provider
	}
	if provider == "" {
		provider = ref.DefaultProvider
	}
	if nodeHint == "" {
		nodeHint = embedded
	}
	resolved := &Resolved{OriginalName: modelName, ModelName: name, RequestModel: name, Provider: provider}
	if !r.cfg.CanRoute() {
		nodeHint = r.cfg.Nodename()
	}
	lookupNode := nodeHint
	if lookupNode != "" && r.cfg.IsLocalNode(lookupNode) {
		lookupNode = r.cfg.Nodename()
	}
	localInference := ref.Inference && !ref.Exact && ref.Registry == "" && ref.SourceID == "" && (lookupNode == "" || r.cfg.IsLocalNode(lookupNode))
	var warmModel, warmProvider string
	var warm bool
	if localInference && r.cfg.WarmLocalIdentity != nil {
		warmModel, warmProvider, warm = r.cfg.WarmLocalIdentity(name, provider)
	}
	replicas, err := r.cfg.Replicas(ctx, name, provider, lookupNode, ref.Registry, cache.ReplicaSelection{Exact: ref.Exact, Detail: ref.Detail, SourceID: ref.SourceID, Populate: localInference && lookupNode != "" && !warm})
	if err != nil {
		return nil, httperr.Error{Status: http.StatusServiceUnavailable, Type: "server_error", Code: string(httperr.CodeClusterUnavailable), Message: "model inventory is unavailable; retry when the cluster is reachable"}
	}
	replicas, err = permittedReplicas(replicas, ref.AllowProvider)
	if err != nil {
		return nil, err
	}
	if len(replicas) == 0 && warm {
		resolved.ModelName, resolved.Provider = warmModel, warmProvider
	}
	if nodeHint != "" {
		if !r.cfg.IsLocalNode(nodeHint) && r.cfg.CanRoute() {
			resolved.Node = nodeHint
		}
		if len(replicas) > 0 {
			return r.selectReplica(resolved, replicas, replicas[0], localInference)
		}
		return resolved, nil
	}
	for _, replica := range replicas {
		if r.cfg.IsLocalNode(replica.Node) {
			return r.selectReplica(resolved, replicas, replica, localInference)
		}
	}
	return r.selectRemoteReplica(resolved, replicas, localInference)
}

// selectRemoteReplica requires a unique remote node after local preference.
func (r *Default) selectRemoteReplica(resolved *Resolved, replicas []*cache.CachedModel, localInference bool) (*Resolved, error) {
	nodes := map[string]*cache.CachedModel{}
	for _, replica := range replicas {
		nodes[strings.ToLower(replica.Node)] = replica
	}
	if len(nodes) > 1 {
		choices := make([]string, 0, len(nodes))
		for _, replica := range nodes {
			choices = append(choices, resolved.OriginalName+"@"+replica.Node)
		}
		sort.Strings(choices)
		return nil, httperr.Error{Status: http.StatusConflict, Type: "invalid_request_error", Code: string(httperr.CodeModelNodeAmbiguous), Message: fmt.Sprintf("model %q is available on several nodes; choose %s", resolved.OriginalName, strings.Join(choices, ", "))}
	}
	if len(replicas) > 0 {
		return r.selectReplica(resolved, replicas, replicas[0], localInference)
	}
	return resolved, nil
}

// permittedReplicas narrows a catalog snapshot without changing its shared slice.
func permittedReplicas(replicas []*cache.CachedModel, allow func(string) bool) ([]*cache.CachedModel, error) {
	if len(replicas) == 0 || allow == nil {
		return replicas, nil
	}
	kept := slices.DeleteFunc(slices.Clone(replicas), func(replica *cache.CachedModel) bool { return !allow(replica.Provider) })
	if len(kept) == 0 {
		return nil, httperr.Error{Status: http.StatusForbidden, Type: "permission_error", Code: "provider_access_denied", Message: "No permitted provider serves this model"}
	}
	return kept, nil
}

// selectReplica commits the catalog identity before completing its provider binding.
func (r *Default) selectReplica(resolved *Resolved, replicas []*cache.CachedModel, replica *cache.CachedModel, localInference bool) (*Resolved, error) {
	name, provider := resolved.ModelName, resolved.Provider
	for _, other := range replicas {
		if strings.EqualFold(other.Provider, replica.Provider) && strings.EqualFold(other.Node, replica.Node) && (!strings.EqualFold(other.SourceRepo, replica.SourceRepo) || !strings.EqualFold(other.SourceID, replica.SourceID) || metadata.ModelNameKey(other.Name) != metadata.ModelNameKey(replica.Name)) {
			return nil, httperr.Error{Status: http.StatusConflict, Type: "invalid_request_error", Code: string(httperr.CodeModelSourceAmbiguous), Message: fmt.Sprintf("model %q has several physical sources on provider %q and node %q; select an exact model name or source_id from GET /zzrouter/v1/models", name, replica.Provider, replica.Node)}
		}
	}
	resolved.Replica = replica
	resolved.ModelName, resolved.RequestModel, resolved.Provider = replica.Model, replica.Name, replica.Provider
	if resolved.ModelName == "" {
		resolved.ModelName = replica.Name
	}
	if resolved.Provider == "" && localInference && r.cfg.IsLocalNode(replica.Node) && r.cfg.WarmLocalIdentity != nil {
		if _, servingProvider, found := r.cfg.WarmLocalIdentity(resolved.ModelName, provider); found {
			resolved.Provider = servingProvider
		}
	}
	if !r.cfg.IsLocalNode(replica.Node) && r.cfg.CanRoute() {
		resolved.Node = replica.Node
	}
	return resolved, nil
}
