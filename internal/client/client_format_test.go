package client

import (
	"strings"
	"testing"
)

func TestFormatHTTPErrorRendersNestedDetailsAsJSON(t *testing.T) {
	body := []byte(`{"code":"UnauthorizedError","message":"cannot assign sysadmin","details":{"errorSubCode":"ROLE_ABOVE_CALLER_LEVEL","yourTopRole":{"key":"sysadmin","level":100},"refusedRoles":[{"key":"sysadmin"}]}}`)
	msg := formatHTTPError(403, body).Error()
	for _, want := range []string{
		"HTTP 403 UnauthorizedError: cannot assign sysadmin",
		"[errorSubCode=ROLE_ABOVE_CALLER_LEVEL]",
		`yourTopRole={"key":"sysadmin","level":100}`,
		`refusedRoles=[{"key":"sysadmin"}]`,
	} {
		if !strings.Contains(msg, want) {
			t.Fatalf("missing %q in %q", want, msg)
		}
	}
	if strings.Contains(msg, "map[") {
		t.Fatalf("Go map syntax leaked: %q", msg)
	}
}

func TestFormatHTTPErrorScalarsUnchanged(t *testing.T) {
	body := []byte(`{"code":"NotFoundError","message":"no results found","details":{"id":"abc"}}`)
	if got := formatHTTPError(404, body).Error(); got != "HTTP 404 NotFoundError: no results found (id=abc)" {
		t.Fatalf("got %q", got)
	}
}
