package settings

import (
	"context"
	"database/sql"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/itsafxal/AutoFilter-Go/internal/cache"
	"github.com/itsafxal/AutoFilter-Go/internal/database/mongodb"
)

const (
	ModeButton = "button"
	ModeList   = "list"
	ModeLink   = "link"
)

// GroupSettings represents per-chat search & display preferences.
type GroupSettings struct {
	ChatID      int64
	ResultMode  string
	AutoDelete  bool
	SpellCheck  bool
	IMDbEnabled bool
	AutoFilter  bool
}

// DefaultGroupSettings returns safe production defaults for a group/private chat.
func DefaultGroupSettings(chatID int64) *GroupSettings {
	return &GroupSettings{
		ChatID:      chatID,
		ResultMode:  ModeButton,
		AutoDelete:  true,
		SpellCheck:  true,
		IMDbEnabled: true,
		AutoFilter:  true,
	}
}

// RuntimeSettings represents global runtime toggles changeable without bot restart.
type RuntimeSettings struct {
	AutoFilterEnabled  bool
	RepairMode         bool
	IMDbGlobalEnabled  bool
	CustomNotFoundText string
}

// Service manages runtime global toggles and per-group settings with bounded caching,
// local SQLite persistence, and optional MongoDB backup.
type Service struct {
	sqlProvider func() *sql.DB
	groupRepoFn func() *mongodb.GroupRepository
	logger      *slog.Logger
	writeMu     *sync.Mutex
	groupCache  *cache.Cache[int64, *GroupSettings]

	rtMu    sync.RWMutex
	runtime RuntimeSettings
}

// NewService constructs a runtime and per-group settings Service.
func NewService(
	sqlProv func() *sql.DB,
	groupRepoFn func() *mongodb.GroupRepository,
	logger *slog.Logger,
) *Service {
	return &Service{
		sqlProvider: sqlProv,
		groupRepoFn: groupRepoFn,
		logger:      logger,
		groupCache:  cache.New[int64, *GroupSettings](2000, 10*time.Minute),
		runtime: RuntimeSettings{
			AutoFilterEnabled: true,
			RepairMode:        false,
			IMDbGlobalEnabled: true,
		},
	}
}

// SetWriteLock configures the shared SQLite write mutex.
func (s *Service) SetWriteLock(mu *sync.Mutex) {
	if s != nil {
		s.writeMu = mu
	}
}

func (s *Service) lockWrite() func() {
	if s != nil && s.writeMu != nil {
		s.writeMu.Lock()
		return s.writeMu.Unlock
	}
	return func() {}
}

func (s *Service) db() *sql.DB {
	if s == nil || s.sqlProvider == nil {
		return nil
	}
	return s.sqlProvider()
}

// ClearCache clears the cached group settings map.
func (s *Service) ClearCache() {
	if s != nil && s.groupCache != nil {
		s.groupCache.Clear()
	}
}

// LoadRuntimeSettings restores persisted global toggles from SQLite on startup.
func (s *Service) LoadRuntimeSettings(ctx context.Context) {
	d := s.db()
	if d == nil {
		return
	}
	rows, err := d.QueryContext(ctx, "SELECT key, value FROM bot_runtime_settings;")
	if err != nil {
		return
	}
	defer rows.Close()

	s.rtMu.Lock()
	defer s.rtMu.Unlock()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			continue
		}
		switch k {
		case "autofilter_enabled":
			if b, err := strconv.ParseBool(v); err == nil {
				s.runtime.AutoFilterEnabled = b
			}
		case "repair_mode":
			if b, err := strconv.ParseBool(v); err == nil {
				s.runtime.RepairMode = b
			}
		case "imdb_global_enabled":
			if b, err := strconv.ParseBool(v); err == nil {
				s.runtime.IMDbGlobalEnabled = b
			}
		case "custom_not_found_text":
			s.runtime.CustomNotFoundText = v
		}
	}
}

func (s *Service) saveRuntimeKV(ctx context.Context, key, val string) error {
	d := s.db()
	if d == nil {
		return nil
	}
	unlock := s.lockWrite()
	defer unlock()
	_, err := d.ExecContext(ctx, `
		INSERT OR REPLACE INTO bot_runtime_settings (key, value, updated_at)
		VALUES (?, ?, ?);
	`, key, val, time.Now().UTC())
	return err
}

// GetRuntime returns a copy of current global runtime settings.
func (s *Service) GetRuntime() RuntimeSettings {
	if s == nil {
		return RuntimeSettings{AutoFilterEnabled: true, IMDbGlobalEnabled: true}
	}
	s.rtMu.RLock()
	defer s.rtMu.RUnlock()
	return s.runtime
}

// IsGlobalAutoFilterEnabled reports whether AutoFilter search is globally active.
func (s *Service) IsGlobalAutoFilterEnabled() bool {
	if s == nil {
		return true
	}
	s.rtMu.RLock()
	defer s.rtMu.RUnlock()
	return s.runtime.AutoFilterEnabled
}

// IsRepairMode reports whether bot-wide repair/maintenance reply mode is enabled.
func (s *Service) IsRepairMode() bool {
	if s == nil {
		return false
	}
	s.rtMu.RLock()
	defer s.rtMu.RUnlock()
	return s.runtime.RepairMode
}

// IsIMDbGlobalEnabled reports whether Tier-3 IMDb spelling auto-correction is enabled globally.
func (s *Service) IsIMDbGlobalEnabled() bool {
	if s == nil {
		return true
	}
	s.rtMu.RLock()
	defer s.rtMu.RUnlock()
	return s.runtime.IMDbGlobalEnabled
}

// SetGlobalAutoFilter toggles AutoFilter globally without restarting.
func (s *Service) SetGlobalAutoFilter(ctx context.Context, enabled bool) error {
	s.rtMu.Lock()
	s.runtime.AutoFilterEnabled = enabled
	s.rtMu.Unlock()
	return s.saveRuntimeKV(ctx, "autofilter_enabled", strconv.FormatBool(enabled))
}

// SetRepairMode toggles Repair Mode globally without restarting.
func (s *Service) SetRepairMode(ctx context.Context, enabled bool) error {
	s.rtMu.Lock()
	s.runtime.RepairMode = enabled
	s.rtMu.Unlock()
	return s.saveRuntimeKV(ctx, "repair_mode", strconv.FormatBool(enabled))
}

// SetIMDbGlobal toggles IMDb correction globally without restarting.
func (s *Service) SetIMDbGlobal(ctx context.Context, enabled bool) error {
	s.rtMu.Lock()
	s.runtime.IMDbGlobalEnabled = enabled
	s.rtMu.Unlock()
	return s.saveRuntimeKV(ctx, "imdb_global_enabled", strconv.FormatBool(enabled))
}

// NormalizeResultMode validates and normalizes ResultMode strings.
func NormalizeResultMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case ModeList:
		return ModeList
	case ModeLink:
		return ModeLink
	default:
		return ModeButton
	}
}

// GetGroupSettings returns active settings for chatID, loading from cache -> SQLite -> MongoDB -> defaults.
func (s *Service) GetGroupSettings(ctx context.Context, chatID int64) *GroupSettings {
	if s == nil || chatID == 0 {
		return DefaultGroupSettings(chatID)
	}
	if cached, ok := s.groupCache.Get(chatID); ok && cached != nil {
		copyCfg := *cached
		return &copyCfg
	}

	if d := s.db(); d != nil {
		var mode string
		var adel, spell, imdb, af int
		err := d.QueryRowContext(ctx, `
			SELECT result_mode, auto_delete, spell_check, imdb_enabled, auto_filter
			FROM group_settings
			WHERE chat_id = ?;
		`, chatID).Scan(&mode, &adel, &spell, &imdb, &af)
		if err == nil {
			gs := &GroupSettings{
				ChatID:      chatID,
				ResultMode:  NormalizeResultMode(mode),
				AutoDelete:  adel != 0,
				SpellCheck:  spell != 0,
				IMDbEnabled: imdb != 0,
				AutoFilter:  af != 0,
			}
			s.groupCache.Set(chatID, gs)
			copyCfg := *gs
			return &copyCfg
		}
	}

	if s.groupRepoFn != nil {
		if gRepo := s.groupRepoFn(); gRepo != nil {
			if grp, err := gRepo.GetGroup(ctx, chatID); err == nil && grp != nil && grp.Settings != nil {
				gs := &GroupSettings{
					ChatID:      chatID,
					ResultMode:  NormalizeResultMode(grp.Settings.ResultMode),
					AutoDelete:  grp.Settings.AutoDelete,
					SpellCheck:  grp.Settings.SpellCheck,
					IMDbEnabled: grp.Settings.IMDbEnabled,
					AutoFilter:  grp.Settings.AutoFilter,
				}
				_ = s.saveGroupSQLite(ctx, gs)
				s.groupCache.Set(chatID, gs)
				copyCfg := *gs
				return &copyCfg
			}
		}
	}

	def := DefaultGroupSettings(chatID)
	s.groupCache.Set(chatID, def)
	copyDef := *def
	return &copyDef
}

// SaveGroupSettings persists per-group settings in SQLite, cache, and MongoDB.
func (s *Service) SaveGroupSettings(ctx context.Context, gs *GroupSettings) error {
	if s == nil || gs == nil || gs.ChatID == 0 {
		return nil
	}
	gs.ResultMode = NormalizeResultMode(gs.ResultMode)

	err := s.saveGroupSQLite(ctx, gs)
	copyCfg := *gs
	s.groupCache.Set(gs.ChatID, &copyCfg)

	if s.groupRepoFn != nil {
		if gRepo := s.groupRepoFn(); gRepo != nil {
			doc := &mongodb.GroupSettingsDoc{
				ResultMode:  gs.ResultMode,
				AutoDelete:  gs.AutoDelete,
				SpellCheck:  gs.SpellCheck,
				IMDbEnabled: gs.IMDbEnabled,
				AutoFilter:  gs.AutoFilter,
				UpdatedAt:   time.Now().UTC(),
			}
			go func(chatID int64, d *mongodb.GroupSettingsDoc) {
				defer func() { _ = recover() }()
				mCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = gRepo.UpdateGroupSettings(mCtx, chatID, d)
			}(gs.ChatID, doc)
		}
	}
	return err
}

func (s *Service) saveGroupSQLite(ctx context.Context, gs *GroupSettings) error {
	d := s.db()
	if d == nil {
		return nil
	}
	boolInt := func(b bool) int {
		if b {
			return 1
		}
		return 0
	}

	unlock := s.lockWrite()
	defer unlock()
	_, err := d.ExecContext(ctx, `
		INSERT OR REPLACE INTO group_settings
		(chat_id, result_mode, auto_delete, spell_check, imdb_enabled, auto_filter, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?);
	`, gs.ChatID, gs.ResultMode, boolInt(gs.AutoDelete), boolInt(gs.SpellCheck), boolInt(gs.IMDbEnabled), boolInt(gs.AutoFilter), time.Now().UTC())
	return err
}
