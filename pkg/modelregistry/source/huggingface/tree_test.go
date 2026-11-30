package huggingface

import (
	"fmt"
	"strings"
	"testing"
)

// TestParseRepoFilesJSON_ExtractsLFSSHA pins the contract that LFS oids
// from HF's card API surface as TreeFileEntry.SHA256 — the download
// path uses this to reject CDN-served bytes that don't match upstream.
// Plain (non-LFS) entries leave SHA256 empty.
func TestParseRepoFilesJSON_ExtractsLFSSHA(t *testing.T) {
	body := []byte(`{"siblings":[
		{"rfilename":"config.json","size":512},
		{"rfilename":"weights.safetensors","size":35,"lfs":{"sha256":"123abc","oid":"other"}},
		{"rfilename":"model.gguf","size":1234567890,
		 "lfs":{"oid":"abc123def4567890","size":1234567890,"pointerSize":134}}
	]}`)
	listing, err := parseRepoFilesJSON(body, "test/repo", "main")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(listing.Files) != 3 {
		t.Fatalf("got %d files, want 3", len(listing.Files))
	}
	for _, f := range listing.Files {
		switch f.Name {
		case "config.json":
			if f.SHA256 != "" {
				t.Errorf("non-LFS file should have empty SHA256, got %q", f.SHA256)
			}
		case "weights.safetensors":
			if f.SHA256 != "123abc" {
				t.Errorf("HF card API lfs.sha256 not extracted: got %q", f.SHA256)
			}
		case "model.gguf":
			if f.SHA256 != "abc123def4567890" {
				t.Errorf("LFS oid not extracted: got %q", f.SHA256)
			}
		}
	}
}

func TestArchitectureListingEvidence(t *testing.T) {
	listing, err := parseRepoFilesJSON([]byte(`{"gguf":{"architecture":"qwen4exp"},"siblings":[{"rfilename":"model.gguf","size":7}]}`), "org/model", "main")
	if err != nil {
		t.Fatal(err)
	}
	if listing.Architecture != "qwen4exp" || len(listing.Files) != 1 {
		t.Fatalf("listing lost architecture or files: %+v", listing)
	}
}

func TestPinnedTreeRequiresRequestedRepoAndRevision(t *testing.T) {
	const sha = "1234567890abcdef1234567890abcdef12345678"
	for _, tc := range []struct {
		id, revision string
		ok           bool
	}{
		{"org/model", sha, true}, {"Org/Model", sha, true}, {"wrong/model", sha, false}, {"Org/Model", strings.ToUpper(sha), false}, {"", "", false},
	} {
		body := []byte(fmt.Sprintf(`{"id":%q,"sha":%q,"siblings":[{"rfilename":"weights","size":7}]}`, tc.id, tc.revision))
		listing, err := parseRepoFilesJSON(body, "org/model", sha)
		if (err == nil) != tc.ok {
			t.Errorf("id %q at %q: error %v", tc.id, tc.revision, err)
		}
		if err == nil && listing.RepositoryID != tc.id {
			t.Errorf("got repository %q, want %q", listing.RepositoryID, tc.id)
		}
	}
}
