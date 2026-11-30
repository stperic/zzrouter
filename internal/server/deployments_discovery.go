package server

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	"github.com/stperic/zzrouter/pkg/config"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stperic/zzrouter/pkg/prov_apps"
)

// checkDiscoverySelection binds the operator's selection before recording any deployment.
func (s *DeploymentsService) checkDiscoverySelection(ctx context.Context, req *DeployRequest) (*metadata.DiscoveryCompatibility, error) {
	if req.DiscoveryRevision == "" {
		return nil, nil
	}
	if s.checkDiscovery == nil {
		return nil, newProblemError(http.StatusServiceUnavailable, "Service Unavailable", "model discovery is unavailable")
	}
	proof, err := s.checkDiscovery(ctx, req.Provider, req.Model, req.DiscoveryRevision, weightInspection{manual: req.Manual, file: req.File})
	if err != nil {
		// Keep the caller-facing 400, 404 or stale-selection 409 through planError.
		return nil, invalidInputf("%w", err)
	}
	if req.Format != proof.Format {
		return nil, invalidInputf("the selected checkpoint requires format %q", proof.Format)
	}
	if (len(proof.Files) == 0 && req.File != "") || (len(proof.Files) > 0 && !slices.Contains(proof.Files, req.File)) {
		return nil, invalidInputf("select the exact file offered for this provider or omit file for a whole checkpoint")
	}
	if selectedWeightsArchitecture(proof, req.File) == "" {
		return nil, invalidInputf("the selected checkpoint has no identifiable architecture")
	}
	req.Model = proof.RepositoryID
	return proof, nil
}

func selectedWeightsArchitecture(proof *metadata.DiscoveryCompatibility, file string) string {
	if file == "" {
		return proof.Architecture
	}
	return proof.FileArchitectures[file]
}

func (s *DeploymentsService) checkDiscoveryRuntime(ctx context.Context, proof *metadata.DiscoveryCompatibility, svc config.ServiceConfig, features []string, node string) error {
	if name := proof.RequiredFeature; name != "" && svc.Features[name].Runtime != proof.Runtime {
		return invalidInputf("provider %q must declare feature %q with runtime %q for this checkpoint", proof.Engine, name, proof.Runtime)
	}
	runtime := proof.Engine
	for _, name := range features {
		f := svc.Features[name]
		if config.FeatureEndpoint(name) == string(prov_apps.EndpointChat) && f.Runtime != "" && (f.When == "" || proof.Runtime != proof.Engine) {
			runtime = f.Runtime
		}
	}
	if runtime != proof.Runtime {
		return invalidInputf("the selected features use %s, but the checkpoint requires %s", runtime, proof.Runtime)
	}

	providers := ProvidersService{router: s.router}
	var installed bool
	var version string
	if runtime == proof.Engine {
		status, err := providers.GetProviderStatus(ctx, proof.Engine, node)
		if err != nil {
			return err
		}
		installed, version = status.Installed, status.Version
	} else {
		env, err := providers.GetProviderEnvironment(ctx, proof.Engine, runtime, node)
		if err != nil {
			return err
		}
		installed = env.Installed && env.Runtime == runtime && env.Provider == proof.Engine
		if proof.Version == "" && env.Node != node {
			installed = installed && s.jobs != nil && s.jobs.ownsNode(node, env.Node)
		}
		if env.InstalledManifest != nil {
			version = env.InstalledManifest.Version
		}
	}
	if proof.Version == "" && !installed {
		return invalidInputf("%w", newProblemError(http.StatusConflict, "Runtime unavailable",
			fmt.Sprintf("Install %s on node %q before downloading this checkpoint.", runtime, node)))
	}
	if proof.Version != "" && (!installed || version != proof.Version) {
		return invalidInputf("%w", newProblemError(http.StatusConflict, "Runtime version mismatch",
			fmt.Sprintf("This checkpoint requires %s %s. Node %q did not report that installed release.", runtime, proof.Version, node)))
	}
	return nil
}

// A same-sized, unhashed config file on another node can belong to a different revision.
func canReusePeerFiles(d *metadata.DownloadRequest) bool {
	return !d.VerifiedDirectory() && (d.EffectiveRevision() == "main" || !slices.ContainsFunc(d.Files, func(f metadata.DownloadFile) bool { return f.SHA256 == "" }))
}
