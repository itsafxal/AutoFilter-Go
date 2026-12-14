package settings

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/amarnathcjd/gogram/telegram"
	"github.com/itsafxal/AutoFilter-Go/internal/plugins"
	"github.com/itsafxal/AutoFilter-Go/internal/search"
	appSettings "github.com/itsafxal/AutoFilter-Go/internal/settings"
)

// Plugin implements /settings (per-group display & search preferences) and /adminsettings (runtime toggles).
type Plugin struct {
	appCtx *plugins.AppContext
}

// New creates a new settings plugin instance.
func New(appCtx *plugins.AppContext) *Plugin {
	return &Plugin{appCtx: appCtx}
}

// Name returns the unique plugin name.
func (p *Plugin) Name() string {
	return "settings"
}

// Commands returns the registered commands for the settings plugin.
func (p *Plugin) Commands() []plugins.CommandDefinition {
	return []plugins.CommandDefinition{
		{
			Name:        "settings",
			Description: "Configure search display mode (Button/List/Link), spell-check, and auto-delete for this chat",
			Usage:       "/settings",
			Category:    "Group Management",
			AdminOnly:   true,
			Handler:     p.HandleGroupSettings,
		},
		{
			Name:        "adminsettings",
			Description: "Configure global runtime toggles (Repair mode, AutoFilter ON/OFF, IMDb, Clear Cache)",
			Usage:       "/adminsettings",
			Category:    "Admin Controls",
			AdminOnly:   true,
			Handler:     p.HandleAdminSettings,
		},
	}
}

// CallbackHandlers registers interactive callback handlers for settings toggles.
func (p *Plugin) CallbackHandlers() []plugins.CallbackDefinition {
	return []plugins.CallbackDefinition{
		{Prefix: "gset#", Handler: p.HandleGroupSettingsCallback},
		{Prefix: "aset#", Handler: p.HandleAdminSettingsCallback},
	}
}

func (p *Plugin) isAdmin(userID int64) bool {
	return p.appCtx != nil && p.appCtx.Config != nil && p.appCtx.Config.IsAdmin(userID)
}

func formatBoolBadge(v bool) string {
	if v {
		return "✅ ON"
	}
	return "❌ OFF"
}

func formatModeLabel(mode string) string {
	switch appSettings.NormalizeResultMode(mode) {
	case appSettings.ModeList:
		return "🔢 List Mode"
	case appSettings.ModeLink:
		return "🔗 Hyperlink Mode"
	default:
		return "🔘 Button Mode"
	}
}

// BuildGroupSettingsView builds the HTML text and inline keyboard for per-group settings.
func BuildGroupSettingsView(gs *appSettings.GroupSettings) (string, *telegram.ReplyInlineMarkup) {
	if gs == nil {
		gs = appSettings.DefaultGroupSettings(0)
	}
	mode := appSettings.NormalizeResultMode(gs.ResultMode)

	text := fmt.Sprintf(
		"⚙️ <b>Group Filter Settings</b>\n\n"+
			"• <b>Chat ID:</b> <code>%d</code>\n"+
			"• <b>Result Mode:</b> <code>%s</code>\n"+
			"• <b>Auto-Filter Search:</b> <code>%s</code>\n"+
			"• <b>Spell Check & Suggestions:</b> <code>%s</code>\n"+
			"• <b>IMDb Auto-Correction:</b> <code>%s</code>\n"+
			"• <b>Filter Auto-Delete:</b> <code>%s</code>\n\n"+
			"<i>Tap any option below to toggle immediately:</i>",
		gs.ChatID,
		formatModeLabel(mode),
		formatBoolBadge(gs.AutoFilter),
		formatBoolBadge(gs.SpellCheck),
		formatBoolBadge(gs.IMDbEnabled),
		formatBoolBadge(gs.AutoDelete),
	)

	btnLabel := func(m, title string) string {
		if mode == m {
			return "✅ " + title
		}
		return title
	}

	cid := gs.ChatID
	kb := telegram.NewKeyboard().
		AddRow(
			telegram.Button.Data(btnLabel(appSettings.ModeButton, "Button"), fmt.Sprintf("gset#mode#%d#%s", cid, appSettings.ModeButton)),
			telegram.Button.Data(btnLabel(appSettings.ModeList, "List"), fmt.Sprintf("gset#mode#%d#%s", cid, appSettings.ModeList)),
			telegram.Button.Data(btnLabel(appSettings.ModeLink, "Link"), fmt.Sprintf("gset#mode#%d#%s", cid, appSettings.ModeLink)),
		).
		AddRow(
			telegram.Button.Data("AutoFilter: "+formatBoolBadge(gs.AutoFilter), fmt.Sprintf("gset#af#%d", cid)),
			telegram.Button.Data("SpellCheck: "+formatBoolBadge(gs.SpellCheck), fmt.Sprintf("gset#spell#%d", cid)),
		).
		AddRow(
			telegram.Button.Data("IMDb Fix: "+formatBoolBadge(gs.IMDbEnabled), fmt.Sprintf("gset#imdb#%d", cid)),
			telegram.Button.Data("AutoDelete: "+formatBoolBadge(gs.AutoDelete), fmt.Sprintf("gset#adel#%d", cid)),
		).
		AddRow(
			telegram.Button.Data("✖️ Close", "close_data"),
		).Build()

	return text, kb
}

// BuildAdminSettingsView builds the HTML text and inline keyboard for global runtime admin settings.
func BuildAdminSettingsView(rt appSettings.RuntimeSettings) (string, *telegram.ReplyInlineMarkup) {
	text := fmt.Sprintf(
		"🛡️ <b>Global Bot Runtime Settings</b>\n\n"+
			"• <b>Auto-Filter Search:</b> <code>%s</code>\n"+
			"• <b>Repair / Maintenance Reply:</b> <code>%s</code>\n"+
			"• <b>IMDb Live Auto-Correction:</b> <code>%s</code>\n\n"+
			"<i>Changes apply immediately without restarting the bot.</i>",
		formatBoolBadge(rt.AutoFilterEnabled),
		formatBoolBadge(rt.RepairMode),
		formatBoolBadge(rt.IMDbGlobalEnabled),
	)

	kb := telegram.NewKeyboard().
		AddRow(
			telegram.Button.Data("AutoFilter: "+formatBoolBadge(rt.AutoFilterEnabled), "aset#af"),
			telegram.Button.Data("RepairMode: "+formatBoolBadge(rt.RepairMode), "aset#repair"),
		).
		AddRow(
			telegram.Button.Data("IMDb Auto-Fix: "+formatBoolBadge(rt.IMDbGlobalEnabled), "aset#imdb"),
			telegram.Button.Data("🧹 Clear Cache", "aset#clearcache"),
		).
		AddRow(
			telegram.Button.Data("✖️ Close", "close_data"),
		).Build()

	return text, kb
}

// HandleGroupSettings handles /settings command.
func (p *Plugin) HandleGroupSettings(m *telegram.NewMessage) error {
	if m == nil {
		return nil
	}
	if p.appCtx == nil || p.appCtx.Settings == nil {
		_, err := m.Reply("⚠️ <b>Settings service unavailable.</b>", &telegram.SendOptions{ParseMode: "html"})
		return err
	}
	gs := p.appCtx.Settings.GetGroupSettings(context.Background(), m.ChatID())
	text, kb := BuildGroupSettingsView(gs)
	_, err := m.Reply(text, &telegram.SendOptions{
		ParseMode:   "html",
		ReplyMarkup: kb,
	})
	return err
}

// HandleAdminSettings handles /adminsettings command.
func (p *Plugin) HandleAdminSettings(m *telegram.NewMessage) error {
	if m == nil {
		return nil
	}
	if p.appCtx == nil || p.appCtx.Settings == nil {
		_, err := m.Reply("⚠️ <b>Settings service unavailable.</b>", &telegram.SendOptions{ParseMode: "html"})
		return err
	}
	rt := p.appCtx.Settings.GetRuntime()
	text, kb := BuildAdminSettingsView(rt)
	_, err := m.Reply(text, &telegram.SendOptions{
		ParseMode:   "html",
		ReplyMarkup: kb,
	})
	return err
}

// HandleGroupSettingsCallback handles gset#... inline button toggles.
func (p *Plugin) HandleGroupSettingsCallback(cb *telegram.CallbackQuery) error {
	if cb == nil {
		return nil
	}
	if !p.isAdmin(cb.SenderID) {
		_, err := cb.Answer("⛔ Admin access required.", &telegram.CallbackOptions{Alert: true})
		return err
	}
	if p.appCtx == nil || p.appCtx.Settings == nil {
		_, err := cb.Answer("⚠️ Settings service unavailable.", &telegram.CallbackOptions{Alert: true})
		return err
	}

	parts := strings.Split(cb.DataString(), "#")
	if len(parts) < 3 {
		return nil
	}
	action := parts[1]
	chatID, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return nil
	}

	ctx := context.Background()
	gs := p.appCtx.Settings.GetGroupSettings(ctx, chatID)
	switch action {
	case "mode":
		if len(parts) >= 4 {
			gs.ResultMode = appSettings.NormalizeResultMode(parts[3])
		}
	case "af":
		gs.AutoFilter = !gs.AutoFilter
	case "spell":
		gs.SpellCheck = !gs.SpellCheck
	case "imdb":
		gs.IMDbEnabled = !gs.IMDbEnabled
	case "adel":
		gs.AutoDelete = !gs.AutoDelete
	default:
		return nil
	}

	if err := p.appCtx.Settings.SaveGroupSettings(ctx, gs); err != nil {
		_, _ = cb.Answer("⚠️ Failed saving settings", &telegram.CallbackOptions{Alert: true})
		return nil
	}

	text, kb := BuildGroupSettingsView(gs)
	_, _ = cb.Edit(text, &telegram.SendOptions{
		ParseMode:   "html",
		ReplyMarkup: kb,
	})
	_, _ = cb.Answer("✅ Updated")
	return nil
}

// HandleAdminSettingsCallback handles aset#... global runtime toggles.
func (p *Plugin) HandleAdminSettingsCallback(cb *telegram.CallbackQuery) error {
	if cb == nil {
		return nil
	}
	if !p.isAdmin(cb.SenderID) {
		_, err := cb.Answer("⛔ Admin access required.", &telegram.CallbackOptions{Alert: true})
		return err
	}
	if p.appCtx == nil || p.appCtx.Settings == nil {
		_, err := cb.Answer("⚠️ Settings service unavailable.", &telegram.CallbackOptions{Alert: true})
		return err
	}

	parts := strings.Split(cb.DataString(), "#")
	if len(parts) < 2 {
		return nil
	}
	action := parts[1]
	ctx := context.Background()
	rt := p.appCtx.Settings.GetRuntime()

	switch action {
	case "af":
		_ = p.appCtx.Settings.SetGlobalAutoFilter(ctx, !rt.AutoFilterEnabled)
	case "repair":
		_ = p.appCtx.Settings.SetRepairMode(ctx, !rt.RepairMode)
	case "imdb":
		newVal := !rt.IMDbGlobalEnabled
		_ = p.appCtx.Settings.SetIMDbGlobal(ctx, newVal)
		if svc, ok := p.appCtx.Search.(*search.Service); ok && svc != nil {
			svc.SetIMDbEnabled(newVal)
		}
	case "clearcache":
		if svc, ok := p.appCtx.Search.(*search.Service); ok && svc != nil {
			svc.ClearCache()
		}
		p.appCtx.Settings.ClearCache()
		_, _ = cb.Answer("🧹 Search & settings cache cleared!", &telegram.CallbackOptions{Alert: true})
		return nil
	default:
		return nil
	}

	updated := p.appCtx.Settings.GetRuntime()
	text, kb := BuildAdminSettingsView(updated)
	_, _ = cb.Edit(text, &telegram.SendOptions{
		ParseMode:   "html",
		ReplyMarkup: kb,
	})
	_, _ = cb.Answer("✅ Updated")
	return nil
}
