package metadata

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSameHuggingFaceID(t *testing.T) {
	require.True(t, SameHuggingFaceID("Qwen/Model-K", "qwen/model-k"))
	require.False(t, SameHuggingFaceID("Qwen/Model-K", "Qwen/Another-K"))
	require.False(t, SameHuggingFaceID("Qwen/Model-K", "Qwen/Model-K"))
}

func TestHistoricalGGUFStemFromExactReference(t *testing.T) {
	for _, file := range []string{"quants/Q #8.gguf", "quants/Q #8-00001-of-00002.gguf"} {
		ref := GGUFFileReference("publisher/model", file)
		require.Equal(t, "Q #8", GGUFFileStem(ref))
		require.True(t, MatchesPhysicalName(ref, "q #8"))
		require.True(t, MatchesPhysicalName(ref, ref))
		require.False(t, MatchesPhysicalName(ref, GGUFFileReference("publisher/model", strings.ToLower(file))))
	}
	require.Empty(t, GGUFFileStem("publisher/model"))
}

func TestParseHuggingFaceReference(t *testing.T) {
	const repo = "Qwen/Qwen2.5-0.5B-Instruct-GPTQ-Int4"
	for _, ref := range []string{repo, "  " + repo + " ", "https://huggingface.co/" + repo,
		"https://HUGGINGFACE.CO/" + repo + "/?share=true#model-card", "https://huggingface.co/" + repo + "/tree/main/"} {
		id, file, err := ParseHuggingFaceReference(ref)
		require.NoError(t, err)
		require.Equal(t, repo, id)
		require.Empty(t, file)
	}
	for _, kind := range []string{"blob", "resolve"} {
		id, file, err := ParseHuggingFaceReference("https://huggingface.co/" + repo + "/" + kind + "/main/quant/My%20Q6_K.gguf?download=true")
		require.NoError(t, err)
		require.Equal(t, repo, id)
		require.Equal(t, "quant/My Q6_K.gguf", file)
	}
	for _, ref := range []string{"", "repo", "datasets/org", "spaces/org/repo", "https://huggingface.co/api/models",
		"http://huggingface.co/org/model", "https://huggingface.co.example.org/org/model", "https://huggingface.co:443/org/model",
		"https://secret@huggingface.co/org/model", "https://huggingface.co/org%2Fmodel", "//huggingface.co/org/model",
		"org/model?download=1", "https://huggingface.co/org/repo/blob/main/config.json", "https://huggingface.co/org/repo/tree/v2",
		"https://huggingface.co/org/repo/resolve/main/../w.gguf", "https://huggingface.co/org/repo/blob/main/x%2Fw.gguf",
		"https://huggingface.co/org/repo/blob/old/w.gguf", "https://huggingface.co/org/repo/blob/main/w%00.gguf",
		"org/../repo", "org/-repo", "org/a..b", "org/repo.git", "org/" + strings.Repeat("a", 97)} {
		id, file, err := ParseHuggingFaceReference(ref)
		require.Error(t, err, ref)
		require.Empty(t, id)
		require.Empty(t, file)
		require.NotContains(t, err.Error(), "secret")
	}
}
