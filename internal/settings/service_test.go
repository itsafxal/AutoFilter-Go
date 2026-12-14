package settings

import (
	"context"
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

func openTestSQLite(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("failed to open memory sqlite: %v", err)
	}
	for _, q := range []string{
		`CREATE TABLE group_settings (
			chat_id INTEGER PRIMARY KEY,
			result_mode TEXT NOT NULL DEFAULT 'button',
			auto_delete INTEGER NOT NULL DEFAULT 1,
			spell_check INTEGER NOT NULL DEFAULT 1,
			imdb_enabled INTEGER NOT NULL DEFAULT 1,
			auto_filter INTEGER NOT NULL DEFAULT 1,
			updated_at TIMESTAMP NOT NULL
		);`,
		`CREATE TABLE bot_runtime_settings (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL,
			updated_at TIMESTAMP NOT NULL
		);`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("schema exec error: %v", err)
		}
	}
	return db
}

func TestSettingsService_GroupAndRuntimePersistence(t *testing.T) {
	db := openTestSQLite(t)
	defer db.Close()

	svc := NewService(func() *sql.DB { return db }, nil, nil)
	ctx := context.Background()

	def := svc.GetGroupSettings(ctx, -100123456)
	if def.ResultMode != ModeButton || !def.AutoDelete || !def.SpellCheck || !def.AutoFilter {
		t.Fatalf("unexpected defaults: %+v", def)
	}

	def.ResultMode = ModeList
	def.AutoDelete = false
	if err := svc.SaveGroupSettings(ctx, def); err != nil {
		t.Fatalf("SaveGroupSettings failed: %v", err)
	}

	svc.ClearCache()
	reloaded := svc.GetGroupSettings(ctx, -100123456)
	if reloaded.ResultMode != ModeList || reloaded.AutoDelete {
		t.Errorf("expected ModeList and AutoDelete=false after reload, got %+v", reloaded)
	}

	if err := svc.SetGlobalAutoFilter(ctx, false); err != nil {
		t.Fatalf("SetGlobalAutoFilter failed: %v", err)
	}
	if err := svc.SetRepairMode(ctx, true); err != nil {
		t.Fatalf("SetRepairMode failed: %v", err)
	}

	svc2 := NewService(func() *sql.DB { return db }, nil, nil)
	svc2.LoadRuntimeSettings(ctx)
	if svc2.IsGlobalAutoFilterEnabled() {
		t.Errorf("expected AutoFilterEnabled=false after runtime reload")
	}
	if !svc2.IsRepairMode() {
		t.Errorf("expected RepairMode=true after runtime reload")
	}
}
