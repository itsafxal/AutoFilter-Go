package settings

import (
	"strings"
	"testing"

	"github.com/itsafxal/AutoFilter-Go/internal/plugins"
	appSettings "github.com/itsafxal/AutoFilter-Go/internal/settings"
)

func TestSettingsPlugin_Metadata(t *testing.T) {
	p := New(&plugins.AppContext{})
	if p.Name() != "settings" {
		t.Errorf("expected plugin name 'settings', got %q", p.Name())
	}
	if len(p.Commands()) != 2 {
		t.Fatalf("expected 2 commands, got %d", len(p.Commands()))
	}
	if len(p.CallbackHandlers()) != 2 {
		t.Fatalf("expected 2 callback handlers, got %d", len(p.CallbackHandlers()))
	}
}

func TestSettingsPlugin_Views(t *testing.T) {
	gs := &appSettings.GroupSettings{
		ChatID:      -100123456,
		ResultMode:  appSettings.ModeList,
		AutoDelete:  true,
		SpellCheck:  false,
		IMDbEnabled: true,
		AutoFilter:  true,
	}
	text, kb := BuildGroupSettingsView(gs)
	if !strings.Contains(text, "List Mode") || !strings.Contains(text, "-100123456") {
		t.Errorf("unexpected group settings text: %s", text)
	}
	if kb == nil || len(kb.Rows) != 4 {
		t.Fatalf("expected 4 keyboard rows in group settings, got %v", kb)
	}

	rtText, rtKB := BuildAdminSettingsView(appSettings.RuntimeSettings{
		AutoFilterEnabled: true,
		RepairMode:        true,
		IMDbGlobalEnabled: true,
	})
	if !strings.Contains(rtText, "Global Bot Runtime Settings") || rtKB == nil || len(rtKB.Rows) != 3 {
		t.Errorf("unexpected admin settings view: %s", rtText)
	}
}
