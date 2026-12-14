package admin

import (
	"testing"

	"github.com/itsafxal/AutoFilter-Go/internal/plugins"
)

func TestAdminPlugin_Metadata(t *testing.T) {
	p := New(&plugins.AppContext{})
	if p.Name() != "admin" {
		t.Errorf("expected plugin name 'admin', got %q", p.Name())
	}

	cmds := p.Commands()
	if len(cmds) != 10 {
		t.Fatalf("expected 10 commands, got %d", len(cmds))
	}

	seen := make(map[string]bool)
	for _, c := range cmds {
		seen[c.Name] = true
	}
	for _, req := range []string{"ban", "unban", "users", "invite", "autofilter", "clearcache", "delete", "deletefiles", "delete_duplicate", "id"} {
		if !seen[req] {
			t.Errorf("missing expected command %q", req)
		}
	}

	cbs := p.CallbackHandlers()
	if len(cbs) != 1 || cbs[0].Prefix != "delf#" {
		t.Errorf("unexpected callback handlers: %+v", cbs)
	}
}
