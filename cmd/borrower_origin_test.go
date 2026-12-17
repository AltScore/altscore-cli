package cmd

import (
	"net/http"
	"strings"
	"testing"
)

// borrower-central: optional borrower `origin`, accepted on POST/PATCH /v1/borrowers,
// 400 BORROWER_ORIGIN_INVALID on any other value.
func borrowersDefForTest() ResourceDef {
	return ResourceDef{
		Name: "borrowers", Singular: "borrower", BasePath: "/v1/borrowers", Module: "borrower_central",
		HasTestMode: true, EnumBodyFlags: []EnumBodyFlag{borrowerOriginFlag},
	}
}

func TestOriginFlagOnlyOnBorrowersCreateAndUpdate(t *testing.T) {
	for _, sub := range []string{"create", "update"} {
		c := findSubcommand(t, "borrowers", sub)
		if c == nil || c.Flags().Lookup("origin") == nil {
			t.Fatalf("borrowers %s has no --origin flag", sub)
		}
		for _, v := range borrowerOriginFlag.Allowed {
			if !strings.Contains(c.Long, v) {
				t.Errorf("borrowers %s --help does not name origin value %q", sub, v)
			}
		}
	}
	for _, name := range []string{"identities", "documents", "deals", "assets"} {
		for _, sub := range []string{"create", "update"} {
			if c := findSubcommand(t, name, sub); c != nil && c.Flags().Lookup("origin") != nil {
				t.Errorf("%s %s must not carry --origin", name, sub)
			}
		}
	}
}

func TestBorrowerOriginFlagMergesIntoBody(t *testing.T) {
	srv, seen := newRecordingBC(t, func(r *http.Request) (int, string) { return 200, `{}` })
	routeLoadClientTo(t, srv.URL)
	def := borrowersDefForTest()

	cases := []struct {
		name       string
		cmd        string
		args       []string
		wantMethod string
		wantPath   string
		wantBody   map[string]any
	}{
		{"create with flag", "create", []string{"--body", `{"persona":"individual"}`, "--origin", "platform"},
			"POST", "/v1/borrowers", map[string]any{"persona": "individual", "origin": "platform"}},
		{"create with flag and is-test", "create", []string{"--body", `{"persona":"business"}`, "--origin", "batch", "--is-test"},
			"POST", "/v1/borrowers", map[string]any{"persona": "business", "origin": "batch", "isTest": true}},
		{"create same value in body and flag", "create", []string{"--body", `{"persona":"individual","origin":"conversational-web"}`, "--origin", "conversational-web"},
			"POST", "/v1/borrowers", map[string]any{"persona": "individual", "origin": "conversational-web"}},
		{"create body only passes through", "create", []string{"--body", `{"persona":"individual","origin":"conversational-whatsapp"}`},
			"POST", "/v1/borrowers", map[string]any{"persona": "individual", "origin": "conversational-whatsapp"}},
		{"update with flag", "update", []string{"b-1", "--body", `{"label":"X"}`, "--origin", "conversational-whatsapp"},
			"PATCH", "/v1/borrowers/b-1", map[string]any{"label": "X", "origin": "conversational-whatsapp"}},
		{"update flag only, no body", "update", []string{"b-1", "--origin", "batch"},
			"PATCH", "/v1/borrowers/b-1", map[string]any{"origin": "batch"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := len(seen())
			c := makeCreateCmd(def)
			if tc.cmd == "update" {
				c = makeUpdateCmd(def)
			}
			if _, _, err := runListCmd(t, c, tc.args...); err != nil {
				t.Fatal(err)
			}
			got := seen()[before:]
			if len(got) != 1 || got[0].method != tc.wantMethod || got[0].path != tc.wantPath {
				t.Fatalf("sent %+v, want one %s %s", got, tc.wantMethod, tc.wantPath)
			}
			if len(got[0].body) != len(tc.wantBody) {
				t.Errorf("body %v, want %v", got[0].body, tc.wantBody)
			}
			for k, v := range tc.wantBody {
				if got[0].body[k] != v {
					t.Errorf("body[%s] = %v, want %v (body %v)", k, got[0].body[k], v, got[0].body)
				}
			}
		})
	}
}

func TestBorrowerOriginFlagRefusedBeforeAnyRequest(t *testing.T) {
	srv, seen := newRecordingBC(t, func(r *http.Request) (int, string) { return 200, `{}` })
	routeLoadClientTo(t, srv.URL)
	def := borrowersDefForTest()

	cases := []struct {
		name    string
		cmd     string
		args    []string
		wantErr string
	}{
		{"unknown value", "create", []string{"--body", `{"persona":"individual"}`, "--origin", "whatsapp"}, "must be one of conversational-whatsapp, conversational-web, conversational-email, conversational-sms, platform, batch"},
		{"wrong case", "update", []string{"b-1", "--body", `{}`, "--origin", "Platform"}, "invalid --origin"},
		{"conflicts with body", "create", []string{"--body", `{"persona":"individual","origin":"batch"}`, "--origin", "platform"}, "conflicts with body"},
		{"conflicts with non-string body", "update", []string{"b-1", "--body", `{"origin":3}`, "--origin", "platform"}, "conflicts with body"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := len(seen())
			c := makeCreateCmd(def)
			if tc.cmd == "update" {
				c = makeUpdateCmd(def)
			}
			_, _, err := runListCmd(t, c, tc.args...)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.wantErr)
			}
			if len(seen()) != before {
				t.Error("a bad --origin must be refused before any request")
			}
		})
	}
}

func TestApplyEnumBodyFlagsLeavesBodyAloneWhenUnset(t *testing.T) {
	empty := ""
	in := []byte(`{"persona":"individual","origin":"anything"}`)
	out, err := applyEnumBodyFlags(in, []EnumBodyFlag{borrowerOriginFlag}, map[string]*string{"origin": &empty}, "borrower")
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != string(in) {
		t.Errorf("an unset flag must not touch the body: got %s", out)
	}
}
