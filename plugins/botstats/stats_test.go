package botstats

import (
	"context"
	"strings"
	"testing"

	"github.com/itsafxal/AutoFilter-Go/internal/plugins"
)

func TestStatsPlugin_Metadata(t *testing.T) {
	p := New(&plugins.AppContext{})
	if p.Name() != "stats" {
		t.Errorf("expected plugin name 'stats', got %q", p.Name())
	}

	cmds := p.Commands()
	if len(cmds) != 2 {
		t.Fatalf("expected 2 commands, got %d", len(cmds))
	}
	if cmds[0].Name != "stats" {
		t.Errorf("expected command name 'stats', got %q", cmds[0].Name)
	}
	if len(cmds[0].Aliases) == 0 || cmds[0].Aliases[0] != "status" {
		t.Errorf("expected alias 'status', got %+v", cmds[0].Aliases)
	}
	if cmds[0].Handler == nil {
		t.Error("expected non-nil handler")
	}
	if cmds[1].Name != "vacuum" {
		t.Errorf("expected command name 'vacuum', got %q", cmds[1].Name)
	}

	cbs := p.CallbackHandlers()
	if len(cbs) != 3 {
		t.Errorf("expected 3 callback handlers, got %d", len(cbs))
	}
}

func TestStatsPlugin_FormatMessage(t *testing.T) {
	sampleStats := BotStats{
		TotalFiles: 295745,
		TotalUsers: 1420,
		TotalChats: 85,
		DB1SizeMB:  12.45,
		DB2SizeMB:  158.20,
		DB3SizeMB:  162.80,
		SQLSizeMB:  84.50,
	}

	msg := FormatStatsMessage(sampleStats)

	// Check header
	if !strings.Contains(msg, "📈 𝐁𝐨𝐭 𝐒𝐭𝐚𝐭𝐢𝐬𝐭𝐢𝐜𝐬 𝐎𝐯𝐞𝐫𝐯𝐢𝐞𝐰 📊") {
		t.Errorf("expected header in message, got: %s", msg)
	}

	// Check totals
	if !strings.Contains(msg, "📚 𝐓𝐨𝐭𝐚𝐥 𝐅𝐢𝐥𝐞𝐬: 295745") {
		t.Errorf("expected files count, got: %s", msg)
	}
	if !strings.Contains(msg, "👥 𝐓𝐨𝐭𝐚𝐥 𝐔𝐬𝐞𝐫𝐬: 1420") {
		t.Errorf("expected users count, got: %s", msg)
	}
	if !strings.Contains(msg, "💬 𝐓𝐨𝐭𝐚𝐥 𝐂𝐡𝐚𝐭𝐬: 85") {
		t.Errorf("expected chats count, got: %s", msg)
	}

	// Check database sizes
	if !strings.Contains(msg, "💾 𝐃𝐚𝐭𝐚𝐛𝐚𝐬𝐞 𝐒𝐢𝐳𝐞𝐬:") {
		t.Errorf("expected database sizes section, got: %s", msg)
	}
	if !strings.Contains(msg, "• 𝐃𝐁𝟏: 12.45 𝐌𝐁") {
		t.Errorf("expected DB1 size, got: %s", msg)
	}
	if !strings.Contains(msg, "• 𝐃𝐁𝟐: 158.20 𝐌𝐁") {
		t.Errorf("expected DB2 size, got: %s", msg)
	}
	if !strings.Contains(msg, "• 𝐃𝐁𝟑: 162.80 𝐌𝐁") {
		t.Errorf("expected DB3 size, got: %s", msg)
	}
	if !strings.Contains(msg, "• 𝐒𝐐𝐋: 84.50 𝐌𝐁") {
		t.Errorf("expected SQL size, got: %s", msg)
	}
}

func TestStatsPlugin_FormatMessage_Blocked(t *testing.T) {
	sampleStats := BotStats{
		TotalFiles: 295745,
		TotalUsers: 1420,
		TotalChats: 85,
		DB1SizeMB:  12.45,
		DB2SizeMB:  513.20,
		DB3SizeMB:  162.80,
		SQLSizeMB:  84.50,
		DB2Blocked: true,
	}

	msg := FormatStatsMessage(sampleStats)
	if !strings.Contains(msg, "• 𝐃𝐁𝟐: 513.20 𝐌𝐁 ⚠️ [FULL]") {
		t.Errorf("expected DB2 FULL indicator, got: %s", msg)
	}
}

func TestStatsPlugin_FormatMessage_Runtime(t *testing.T) {
	sampleStats := BotStats{
		TotalFiles: 100,
		MemAllocMB: 42.5,
		MemSysMB:   96.0,
		Goroutines: 18,
	}

	msg := FormatStatsMessage(sampleStats)
	if !strings.Contains(msg, "42.5 / 96.0") {
		t.Errorf("expected RAM metrics in runtime section, got: %s", msg)
	}
	if !strings.Contains(msg, "18") {
		t.Errorf("expected goroutines count in runtime section, got: %s", msg)
	}
}

func TestStatsPlugin_BuildStatsContent(t *testing.T) {
	appCtx := &plugins.AppContext{}
	p := New(appCtx)

	text, markup := p.buildStatsContent(context.Background())
	if !strings.Contains(text, "📈 𝐁𝐨𝐭 𝐒𝐭𝐚𝐭𝐢𝐬𝐭𝐢𝐜𝐬 𝐎𝐯𝐞𝐫𝐯𝐢𝐞𝐰 📊") {
		t.Errorf("unexpected stats text: %s", text)
	}
	if markup == nil || len(markup.Rows) < 2 {
		t.Fatalf("expected at least 2 rows of buttons, got %v", markup)
	}
}
