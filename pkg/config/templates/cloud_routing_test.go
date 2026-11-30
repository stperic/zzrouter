package templates

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestAzureCatalogUpgradePreservesOperatorEndpoints(t *testing.T) {
	const retired = "/deployments?api-version=2023-03-15-preview"
	for _, tc := range []struct{ provider, oldPath, want string }{
		{"azure", retired, ""},
		{"azure", "/operator/deployments", "/operator/deployments"},
		{"bedrock", retired, retired},
	} {
		t.Run(tc.provider+tc.oldPath, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, InstallDefaults(dir))
			file := filepath.Join(dir, "cloud", tc.provider, "config.yaml")
			live, err := os.ReadFile(file)
			require.NoError(t, err)
			var doc map[string]any
			require.NoError(t, yaml.Unmarshal(live, &doc))
			doc["runtime"].(map[string]any)["models_path"] = tc.oldPath
			live, err = yaml.Marshal(doc)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(file, live, 0600))
			_, err = ReconcileManagedSpine(dir)
			require.NoError(t, err)
			live, err = os.ReadFile(file)
			require.NoError(t, err)
			require.NoError(t, yaml.Unmarshal(live, &doc))
			require.Equal(t, tc.want, doc["runtime"].(map[string]any)["models_path"])
		})
	}
}

func TestCloudRoutingDefaultsReachExistingInstalls(t *testing.T) {
	template := []byte("connection: {}\nruntime:\n  openai_path: /compatible\n  models_path: ''\n")
	for _, tc := range []struct{ name, runtime, wantPath, wantModels string }{
		{"missing", "endpoint: https://operator.test\n", "/compatible", ""},
		{"explicit", "endpoint: https://operator.test\n  openai_path: /operator\n  models_path: /catalog\n", "/operator", "/catalog"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			live := []byte("enabled: true\nruntime:\n  " + tc.runtime)
			got, _, err := mergeManagedSpine(live, template, nil)
			require.NoError(t, err)
			var doc map[string]any
			require.NoError(t, yaml.Unmarshal(got, &doc))
			runtime := doc["runtime"].(map[string]any)
			require.Equal(t, "https://operator.test", runtime["endpoint"])
			require.Equal(t, tc.wantPath, runtime["openai_path"])
			require.Equal(t, tc.wantModels, runtime["models_path"])
			again, changed, err := mergeManagedSpine(got, template, nil)
			require.NoError(t, err)
			require.False(t, changed)
			require.Equal(t, got, again)
		})
	}
}
