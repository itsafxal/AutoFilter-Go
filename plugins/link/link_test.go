package link

import (
	"testing"

	"github.com/itsafxal/AutoFilter-Go/internal/plugins"
)

func TestLinkPlugin_Metadata(t *testing.T) {
	p := New(&plugins.AppContext{})
	if p.Name() != "link" {
		t.Errorf("expected plugin name 'link', got %q", p.Name())
	}
	cmds := p.Commands()
	if len(cmds) != 2 {
		t.Fatalf("expected 2 commands (/link, /plink), got %d", len(cmds))
	}
	if cmds[0].Name != "link" || cmds[1].Name != "plink" {
		t.Errorf("unexpected commands: %+v", cmds)
	}
}
