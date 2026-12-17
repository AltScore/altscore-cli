package cmd

import (
	"encoding/json"
	"testing"
)

func TestBuildLegacyRedirectBody(t *testing.T) {
	cases := []struct {
		name, alias, version, enabled string
		want                          map[string]any
		wantErr                       bool
	}{
		{name: "every version omits legacyVersion", alias: "kyc", enabled: "true",
			want: map[string]any{"legacyAlias": "kyc", "enabled": true}},
		{name: "one version", alias: "kyc", version: "v1", enabled: "false",
			want: map[string]any{"legacyAlias": "kyc", "enabled": false, "legacyVersion": "v1"}},
		{name: "missing alias", enabled: "true", wantErr: true},
		{name: "missing enabled", alias: "kyc", wantErr: true},
		{name: "bad enabled", alias: "kyc", enabled: "si", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := buildLegacyRedirectBody(tc.alias, tc.version, tc.enabled)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got body %s", raw)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			for k, v := range tc.want {
				if got[k] != v {
					t.Fatalf("%s: got %v, want %v", k, got[k], v)
				}
			}
		})
	}
}
