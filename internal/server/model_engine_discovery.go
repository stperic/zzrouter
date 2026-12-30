package server

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	"github.com/gin-gonic/gin"
	"github.com/stperic/zzrouter/pkg/config"
	"github.com/stperic/zzrouter/pkg/config/backend"
	"github.com/stperic/zzrouter/pkg/constants"
	"github.com/stperic/zzrouter/pkg/httperr"
	"github.com/stperic/zzrouter/pkg/modelregistry"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stperic/zzrouter/pkg/modelregistry/search"
	"github.com/stperic/zzrouter/pkg/ui"
)

type weightInspection struct {
	manual bool
	file   string // Exact GGUF entrypoint for a direct import.
}

type discoveryCheck func(ctx context.Context, engine, repo, revision string, selection weightInspection) (*metadata.DiscoveryCompatibility, error)

func isDiscoveryEngine(engine string, svc config.ServiceConfig) bool {
	return search.SupportsEngine(engine) && svc.LaunchesProcess() && svc.Search != nil && svc.Search.Registry == constants.RepoHuggingFace
}

func resolveDiscoveryProfile(cfg *config.AppsConfig, engine string, manual bool) (search.EngineProfile, error) {
	svc, ok := cfg.LookupApp(engine)
	if !ok || !isDiscoveryEngine(engine, svc) {
		return search.EngineProfile{}, newProblemError(http.StatusBadRequest, "Unknown discovery provider", fmt.Sprintf("%s is not configured for Hugging Face model discovery", engine))
	}
	var architectures []string
	if svc.Capabilities != nil {
		architectures = svc.Capabilities.Architectures
	}
	var p search.EngineProfile
	var err error
	if manual {
		p, err = search.NewManualEngineProfile(engine, architectures...)
	} else {
		var visionVersion string
		if feature := svc.Features["vision"]; feature.Runtime != "" {
			if r, resolveErr := svc.ResolveInstall("", feature.Runtime); resolveErr == nil && r.Recipe.PinnedVersion != nil {
				visionVersion = *r.Recipe.PinnedVersion
			}
		}
		p, err = search.NewEngineProfile(engine, svc.PinnedVersion, visionVersion, architectures...)
	}
	if err != nil {
		return p, newRouteProblemError(http.StatusNotImplemented, "Model discovery unavailable", err.Error(), httperr.CodeModelDiscoveryUnavailable, "")
	}
	if svc.Capabilities == nil || !modelregistry.FormatSupported(svc.Capabilities.Formats, p.Format()) {
		return p, newRouteProblemError(http.StatusNotImplemented, "Model discovery unavailable",
			fmt.Sprintf("%s has no declared support for %s weights", engine, p.Format()), httperr.CodeModelDiscoveryUnavailable, "")
	}
	return p, nil
}

func discoveryEnabled(svc config.ServiceConfig) bool {
	if svc.IsEnabled() {
		return true
	}
	for node := range svc.Nodes {
		if enabled := svc.EnabledOn(node); enabled != nil && *enabled {
			return true
		}
	}
	return false
}

func (s *ModelSearchService) engineDiscoveryProviders(cfg *config.AppsConfig) []gin.H {
	registry, _ := cfg.LookupApp(constants.RepoHuggingFace)
	target, connected := s.backend.Target(constants.RepoHuggingFace)
	connected = connected && (!target.Cloud || target.Configured)
	var providers []gin.H
	cfg.RangeApps(func(key string, svc config.ServiceConfig) bool {
		if !isDiscoveryEngine(key, svc) {
			return true
		}
		profile, err := resolveDiscoveryProfile(cfg, key, false)
		manualProfile, manualErr := resolveDiscoveryProfile(cfg, key, true)
		row := gin.H{
			"name": key, "registry": constants.RepoHuggingFace, "display_name": svc.Name, "description": svc.Description,
			"supported_features": []string{"search"}, "icon": ui.GetProviderEmojiRaw(key),
			"configured": true, "enabled": discoveryEnabled(svc), "discovery_supported": err == nil, "discovery_available": connected && err == nil,
		}
		if manualErr == nil {
			row["weight_format"] = manualProfile.Format()
			row["manual_huggingface"] = connected
		}
		if query := profile.BrowseQuery(); err == nil && query != "" {
			row["browse_query"] = query
		}
		if registry.Search != nil {
			sorts := slices.Clone(registry.Search.SortOptions)
			defaultSort := profile.DefaultSort()
			if index := slices.Index(sorts, defaultSort); err == nil && index > 0 {
				copy(sorts[1:index+1], sorts[:index])
				sorts[0] = defaultSort
			}
			row["sort_options"], row["client_sorts"], row["has_tags"] = sorts, registry.Search.ClientSorts, registry.Search.HasTags
		}
		providers = append(providers, row)
		return true
	})
	return providers
}

// checkEngineModel rereads the repository head to bind a selection to the bytes reviewed.
func (s *ModelSearchService) checkEngineModel(ctx context.Context, engine, repo, expectedRevision string, selection weightInspection) (*metadata.DiscoveryCompatibility, error) {
	target, ok := s.backend.Target(constants.RepoHuggingFace)
	if !ok || target.Cloud && !target.Configured {
		return nil, newRouteProblemError(http.StatusServiceUnavailable, "Provider connection unavailable", "Hugging Face discovery connection is unavailable", httperr.CodeProviderConnectionUnavailable, "")
	}
	return s.checkEngineAtTarget(ctx, engine, repo, expectedRevision, target, selection)
}

func (s *ModelSearchService) checkEngineAtTarget(ctx context.Context, engine, repo, expectedRevision string, target *backend.Resolved, selection weightInspection) (*metadata.DiscoveryCompatibility, error) {
	if !metadata.ValidHuggingFaceID(repo) {
		return nil, newProblemError(http.StatusBadRequest, "Bad Request", "Hugging Face model id must be in org/repo form")
	}
	if expectedRevision != "" && !search.ValidDiscoveryRevision(expectedRevision) {
		return nil, newProblemError(http.StatusBadRequest, "Bad Request", "discovery revision must be a full Hugging Face commit SHA")
	}
	profile, err := resolveDiscoveryProfile(s.appsConfig(), engine, selection.manual)
	if err != nil {
		return nil, err
	}
	client := search.NewClient(search.ClientOptions{Target: target, Discovery: s.hubDiscovery})
	var proof *metadata.DiscoveryCompatibility
	switch {
	case selection.manual && selection.file != "":
		if profile.Format() != metadata.FormatGGUF {
			return nil, newProblemError(http.StatusBadRequest, "Invalid file selection", "This engine requires the model page and a whole directory checkpoint")
		}
		proof, err = client.CheckManualEngineFile(ctx, repo, "", profile, selection.file)
	case selection.manual:
		proof, err = client.CheckManualEngineModel(ctx, repo, "", profile)
	default:
		proof, err = client.CheckEngineModel(ctx, repo, "", profile)
	}
	if err != nil {
		if problem := hubDiscoveryProblem(err); problem != nil {
			return nil, problem
		}
		return nil, newProblemError(http.StatusBadGateway, "Bad Gateway", fmt.Sprintf("Unable to inspect %s weights for %s: %s", repo, engine, err))
	}
	if expectedRevision != "" && (proof == nil || expectedRevision != proof.Revision) {
		return nil, newProblemError(http.StatusConflict, "Model selection changed", "Review the current repository and select its weights again")
	}
	if proof == nil {
		if selection.manual {
			return nil, newProblemError(http.StatusNotFound, "Model weights unavailable", fmt.Sprintf("No complete %s checkpoint for %s was found in the accessible repository %s. Check the repository, its access and the selected provider.", profile.Format(), engine, repo))
		}
		return nil, newProblemError(http.StatusNotFound, "Model not found", fmt.Sprintf("No verified %s download for %s", engine, repo))
	}
	return proof, nil
}

func applyDiscoveryCompatibility(result *metadata.DiscoveryResult, proof *metadata.DiscoveryCompatibility) {
	if proof == nil {
		return
	}
	result.Discovery.Compatibility = proof
	result.Discovery.VariantCount = max(1, len(proof.Files))
	if len(proof.Files) > 0 {
		// A repository total includes unrelated quantizations and projectors.
		result.Discovery.SizeBytes = 0
	}
}

// restrictVariants keeps the exact, complete entrypoints accepted by the engine
// and chooses the default again among those the user can actually download.
func restrictVariants(result *metadata.HuggingFaceVariantsResponse, proof *metadata.DiscoveryCompatibility) {
	allowed := make(map[string]bool, len(proof.Files))
	for _, f := range proof.Files {
		allowed[f] = proof.FileArchitectures[f] != ""
	}
	result.Variants = slices.DeleteFunc(result.Variants, func(v metadata.GGUFVariant) bool { return !allowed[v.File] })
	for i := range result.Variants {
		result.Variants[i].Architecture = proof.FileArchitectures[result.Variants[i].File]
		result.Variants[i].Recommended = false
		result.Variants[i].RecommendationReason = ""
	}
	markRecommended(result.Variants)
}
