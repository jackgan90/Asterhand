package web

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/jackgan90/Asterhand/internal/workspace/contract"
)

func TestWebNormalizationVectors(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "tests", "web-normalize-vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		Name        string          `json:"name"`
		Tool        string          `json:"tool"`
		Args        json.RawMessage `json:"args"`
		Canonical   json.RawMessage `json:"canonical"`
		DigestInput string          `json:"digestInput"`
		Digest      string          `json:"digest"`
		Error       string          `json:"error"`
	}
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	for _, v := range vectors {
		t.Run(v.Name, func(t *testing.T) {
			got, digestInput, digest, err := NormalizeRawArgs(v.Tool, v.Args)
			if v.Error != "" {
				if contract.Code(err) != v.Error {
					t.Fatalf("NormalizeRawArgs error=%v, want %s", err, v.Error)
				}
				return
			}
			if err != nil {
				t.Fatalf("NormalizeRawArgs unexpected error: %v", err)
			}
			if digestInput != v.DigestInput {
				t.Fatalf("digestInput=%q, want %q", digestInput, v.DigestInput)
			}
			if digest != v.Digest {
				t.Fatalf("digest=%q, want %q", digest, v.Digest)
			}
			if !DigestValid(digest) {
				t.Fatalf("digest failed DigestValid: %q", digest)
			}
			// Verify canonical JSON matches JS canonical object and also round-trips through ParseBridgeArgs.
			gotJSON, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			var gotMap, wantMap map[string]any
			if err := json.Unmarshal(gotJSON, &gotMap); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(v.Canonical, &wantMap); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(gotMap, wantMap) {
				t.Fatalf("canonical=%v, want %v", gotMap, wantMap)
			}
			bridgeArgs, bridgeDigest, err := ParseBridgeArgs(v.Tool, v.Canonical)
			if err != nil {
				t.Fatalf("ParseBridgeArgs(canonical) error: %v", err)
			}
			if bridgeDigest != v.Digest || !reflect.DeepEqual(bridgeArgs, got) {
				t.Fatalf("bridge mismatch: args=%+v digest=%q", bridgeArgs, bridgeDigest)
			}
		})
	}
}

func TestParseBridgeArgsRemainsStrict(t *testing.T) {
	cases := []struct {
		name string
		tool string
		raw  string
	}{
		{"search_float_count", SearchTool, `{"query":"Go","count":3.0}`},
		{"search_alias_rejected", SearchTool, `{"query":"Go","max_results":3}`},
		{"search_null_alias_rejected", SearchTool, `{"query":"Go","count":3,"max_results":null}`},
		{"fetch_float_max_chars", FetchTool, `{"url":"https://example.com","maxChars":1200.0}`},
		{"fetch_alias_rejected", FetchTool, `{"url":"https://example.com","max_chars":1200}`},
		{"fetch_null_alias_rejected", FetchTool, `{"url":"https://example.com","maxChars":1200,"max_chars":null}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := ParseBridgeArgs(tc.tool, json.RawMessage(tc.raw)); contract.Code(err) != "invalid_request" {
				t.Fatalf("ParseBridgeArgs(%s) err=%v, want invalid_request", tc.raw, err)
			}
		})
	}
}

func TestNormalizeRawArgsRejectsNullCanonicalEvenWhenAliasValid(t *testing.T) {
	cases := []struct {
		name string
		tool string
		raw  string
	}{
		{"search_null_count_valid_alias", SearchTool, `{"query":"Go","count":null,"max_results":3}`},
		{"search_null_domains_valid_alias", SearchTool, `{"query":"Go","domains":null,"domain_filter":["example.com"]}`},
		{"fetch_null_max_chars_valid_alias", FetchTool, `{"url":"https://example.com","maxChars":null,"max_chars":1200}`},
		{"fetch_null_extract_mode_valid_alias", FetchTool, `{"url":"https://example.com","extractMode":null,"extract_mode":"text"}`},
		{"search_count_overflow_float", SearchTool, `{"query":"Go","count":1e308}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, _, err := NormalizeRawArgs(tc.tool, json.RawMessage(tc.raw)); contract.Code(err) != "invalid_request" {
				t.Fatalf("NormalizeRawArgs(%s) err=%v, want invalid_request", tc.raw, err)
			}
		})
	}
}
