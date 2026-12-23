package cmd

import (
	"reflect"
	"strings"
	"testing"
)

var testCatalogue = []tenantRole{
	{ID: "r-risk", Key: "risk_manager", Name: "Risk Manager"},
	{ID: "r-de", Key: "data_entry", Name: "Data Entry"},
	{ID: "r-dea", Key: "data_entry_admin", Name: "Data Entry Admin"},
	{ID: "r-dup1", Key: "ops_a", Name: "Ops"},
	{ID: "r-dup2", Key: "ops_b", Name: "Ops"},
}

func TestMatchRoleIDsByNameKeyAndID(t *testing.T) {
	got, err := matchRoleIDs(testCatalogue, []string{"risk manager", "data_entry", "r-dea", "Risk Manager"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"r-risk", "r-de", "r-dea"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestMatchRoleIDsUnknownAndAmbiguous(t *testing.T) {
	if _, err := matchRoleIDs(testCatalogue, []string{"nope"}); err == nil || !strings.Contains(err.Error(), "unknown role") {
		t.Fatalf("want unknown role error, got %v", err)
	}
	_, err := matchRoleIDs(testCatalogue, []string{"Ops"})
	if err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("want ambiguous error, got %v", err)
	}
	// the key disambiguates
	if got, err := matchRoleIDs(testCatalogue, []string{"ops_b"}); err != nil || got[0] != "r-dup2" {
		t.Fatalf("got %v %v", got, err)
	}
}

func TestMatchTenantUserByIDOrEmail(t *testing.T) {
	users := []tenantUser{{ID: "u-1", Email: "Ana@Example.com"}}
	if u, err := matchTenantUser(users, "ana@example.com"); err != nil || u.ID != "u-1" {
		t.Fatalf("by email: %v %v", u, err)
	}
	if u, err := matchTenantUser(users, "u-1"); err != nil || u.Email == "" {
		t.Fatalf("by id: %v %v", u, err)
	}
	if _, err := matchTenantUser(users, "x@example.com"); err == nil {
		t.Fatal("want not found")
	}
}

func TestUsersCommandsRegistered(t *testing.T) {
	for _, sub := range []string{"list", "roles", "invite", "add-roles", "remove-roles", "resend-invite", "remove"} {
		cmd, _, err := rootCmd.Find([]string{"users", sub})
		if err != nil || cmd.Name() != sub {
			t.Fatalf("altscore users %s not registered: %v", sub, err)
		}
	}
}
