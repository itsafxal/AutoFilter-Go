package admin

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/amarnathcjd/gogram/telegram"
	"github.com/itsafxal/AutoFilter-Go/internal/cache"
	"github.com/itsafxal/AutoFilter-Go/internal/commands"
	"github.com/itsafxal/AutoFilter-Go/internal/plugins"
	"github.com/itsafxal/AutoFilter-Go/internal/search"
	"github.com/itsafxal/AutoFilter-Go/plugins/channel"
)

// Plugin implements essential moderation, database cleanup, and utility commands
// (/ban, /unban, /users, /invite, /autofilter, /clearcache, /delete, /deletefiles, /delete_duplicate, /id).
type Plugin struct {
	appCtx        *plugins.AppContext
	pendingDelete *cache.Cache[string, string]
	seq           uint64
}

// New creates a new admin plugin instance.
func New(appCtx *plugins.AppContext) *Plugin {
	return &Plugin{
		appCtx:        appCtx,
		pendingDelete: cache.New[string, string](500, 10*time.Minute),
	}
}

// Name returns the unique plugin name.
func (p *Plugin) Name() string {
	return "admin"
}

// Commands returns the admin and user utility commands.
func (p *Plugin) Commands() []plugins.CommandDefinition {
	return []plugins.CommandDefinition{
		{
			Name:        "ban",
			Description: "Ban a user from using bot delivery and features",
			Usage:       "/ban <user_id|reply> [reason]",
			Category:    "Admin Controls",
			AdminOnly:   true,
			Handler:     p.HandleBan,
		},
		{
			Name:        "unban",
			Description: "Unban a previously banned user",
			Usage:       "/unban <user_id|reply>",
			Category:    "Admin Controls",
			AdminOnly:   true,
			Handler:     p.HandleUnban,
		},
		{
			Name:        "users",
			Description: "View user statistics (total, active, banned)",
			Usage:       "/users",
			Category:    "Admin Controls",
			AdminOnly:   true,
			Handler:     p.HandleUsers,
		},
		{
			Name:        "invite",
			Description: "Generate an invite link for a connected group or channel",
			Usage:       "/invite <chat_id>",
			Category:    "Group Management",
			AdminOnly:   true,
			Handler:     p.HandleInvite,
		},
		{
			Name:        "autofilter",
			Description: "Enable or disable Auto-Filter search globally at runtime",
			Usage:       "/autofilter <on|off>",
			Category:    "Admin Controls",
			AdminOnly:   true,
			Handler:     p.HandleAutoFilterToggle,
		},
		{
			Name:        "clearcache",
			Description: "Flush search, suggestion, IMDb, and settings caches",
			Usage:       "/clearcache",
			Category:    "Developer Tools",
			AdminOnly:   true,
			Handler:     p.HandleClearCache,
		},
		{
			Name:        "delete",
			Description: "Delete an indexed file by replying to media or providing file_id",
			Usage:       "/delete <file_id|reply>",
			Category:    "Indexing",
			AdminOnly:   true,
			Handler:     p.HandleDeleteFile,
		},
		{
			Name:        "deletefiles",
			Description: "Delete indexed media files matching a keyword (with confirmation)",
			Usage:       "/deletefiles <keyword>",
			Category:    "Indexing",
			AdminOnly:   true,
			Handler:     p.HandleDeleteFiles,
		},
		{
			Name:        "delete_duplicate",
			Description: "Scan and delete duplicate (file_name, file_size) entries from SQLite & MongoDB",
			Usage:       "/delete_duplicate",
			Category:    "Indexing",
			AdminOnly:   true,
			Handler:     p.HandleDeleteDuplicates,
		},
		{
			Name:        "id",
			Description: "Show Telegram User ID, Chat ID, Message ID, and replied File ID",
			Usage:       "/id",
			Category:    "User Commands",
			AdminOnly:   false,
			Handler:     p.HandleID,
		},
	}
}

// CallbackHandlers registers confirmation callbacks for batch deletions.
func (p *Plugin) CallbackHandlers() []plugins.CallbackDefinition {
	return []plugins.CallbackDefinition{
		{Prefix: "delf#", Handler: p.HandleDeleteFilesCallback},
	}
}

func (p *Plugin) clearSearchCaches() {
	if p.appCtx == nil {
		return
	}
	if p.appCtx.Search != nil {
		if svc, ok := p.appCtx.Search.(*search.Service); ok && svc != nil {
			svc.ClearCache()
		}
	}
	if p.appCtx.Settings != nil {
		p.appCtx.Settings.ClearCache()
	}
}

func resolveTargetUserID(m *telegram.NewMessage) (int64, string) {
	args := strings.Fields(m.Text())
	if m.IsReply() {
		if reply, err := m.GetReplyMessage(); err == nil && reply != nil {
			uid := reply.SenderID()
			if uid == 0 && reply.Sender != nil {
				uid = reply.Sender.ID
			}
			reason := ""
			if len(args) > 1 {
				reason = strings.Join(args[1:], " ")
			}
			return uid, reason
		}
	}
	if len(args) >= 2 {
		uid, err := strconv.ParseInt(args[1], 10, 64)
		if err == nil && uid > 0 {
			reason := ""
			if len(args) > 2 {
				reason = strings.Join(args[2:], " ")
			}
			return uid, reason
		}
	}
	return 0, ""
}

// HandleBan bans a user by ID or replied message.
func (p *Plugin) HandleBan(m *telegram.NewMessage) error {
	if m == nil {
		return nil
	}
	if p.appCtx == nil || p.appCtx.DB == nil || p.appCtx.DB.UserRepo() == nil {
		_, err := m.Reply("⚠️ <b>Database unavailable.</b>", &telegram.SendOptions{ParseMode: "html"})
		return err
	}

	targetID, reason := resolveTargetUserID(m)
	if targetID <= 0 {
		_, err := m.Reply("💡 <b>Usage:</b> <code>/ban &lt;user_id&gt; [reason]</code> or reply to a user's message.", &telegram.SendOptions{ParseMode: "html"})
		return err
	}
	if p.appCtx.Config != nil && p.appCtx.Config.IsAdmin(targetID) {
		_, err := m.Reply("⛔ <b>Cannot ban an admin/owner.</b>", &telegram.SendOptions{ParseMode: "html"})
		return err
	}
	if reason == "" {
		reason = "Banned by administrator"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = p.appCtx.DB.UserRepo().AddUser(ctx, targetID, "User")
	if err := p.appCtx.DB.UserRepo().BanUser(ctx, targetID, reason); err != nil {
		_, rErr := m.Reply(fmt.Sprintf("❌ <b>Failed to ban user:</b> <code>%s</code>", commands.EscapeHTML(err.Error())), &telegram.SendOptions{ParseMode: "html"})
		return rErr
	}

	_, err := m.Reply(
		fmt.Sprintf("🚫 <b>User Banned</b>\n• <b>User ID:</b> <code>%d</code>\n• <b>Reason:</b> %s", targetID, commands.EscapeHTML(reason)),
		&telegram.SendOptions{ParseMode: "html"},
	)
	return err
}

// HandleUnban removes a ban for a user by ID or replied message.
func (p *Plugin) HandleUnban(m *telegram.NewMessage) error {
	if m == nil {
		return nil
	}
	if p.appCtx == nil || p.appCtx.DB == nil || p.appCtx.DB.UserRepo() == nil {
		_, err := m.Reply("⚠️ <b>Database unavailable.</b>", &telegram.SendOptions{ParseMode: "html"})
		return err
	}

	targetID, _ := resolveTargetUserID(m)
	if targetID <= 0 {
		_, err := m.Reply("💡 <b>Usage:</b> <code>/unban &lt;user_id&gt;</code> or reply to a user's message.", &telegram.SendOptions{ParseMode: "html"})
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.appCtx.DB.UserRepo().RemoveBan(ctx, targetID); err != nil {
		_, rErr := m.Reply(fmt.Sprintf("❌ <b>Failed to unban user:</b> <code>%s</code>", commands.EscapeHTML(err.Error())), &telegram.SendOptions{ParseMode: "html"})
		return rErr
	}

	_, err := m.Reply(
		fmt.Sprintf("✅ <b>User Unbanned:</b> <code>%d</code>", targetID),
		&telegram.SendOptions{ParseMode: "html"},
	)
	return err
}

// HandleUsers displays user database statistics.
func (p *Plugin) HandleUsers(m *telegram.NewMessage) error {
	if m == nil {
		return nil
	}
	if p.appCtx == nil || p.appCtx.DB == nil || p.appCtx.DB.UserRepo() == nil {
		_, err := m.Reply("⚠️ <b>User repository unavailable.</b>", &telegram.SendOptions{ParseMode: "html"})
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	total, _ := p.appCtx.DB.UserRepo().TotalUsersCount(ctx)
	active, _ := p.appCtx.DB.UserRepo().ActiveUsersCount(ctx)
	banned := total - active
	if banned < 0 {
		banned = 0
	}

	_, err := m.Reply(
		fmt.Sprintf(
			"👥 <b>User Statistics</b>\n\n"+
				"• <b>Total Users:</b> <code>%d</code>\n"+
				"• <b>Active Users:</b> <code>%d</code>\n"+
				"• <b>Banned Users:</b> <code>%d</code>",
			total, active, banned,
		),
		&telegram.SendOptions{ParseMode: "html"},
	)
	return err
}

// HandleInvite generates a chat invite link for a specified chat_id.
func (p *Plugin) HandleInvite(m *telegram.NewMessage) error {
	if m == nil {
		return nil
	}
	fields := strings.Fields(m.Text())
	if len(fields) < 2 {
		_, err := m.Reply("💡 <b>Usage:</b> <code>/invite &lt;chat_id&gt;</code>", &telegram.SendOptions{ParseMode: "html"})
		return err
	}
	chatID, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil || chatID == 0 {
		_, rErr := m.Reply("❌ <b>Invalid chat ID.</b>", &telegram.SendOptions{ParseMode: "html"})
		return rErr
	}
	if p.appCtx == nil || p.appCtx.Client == nil {
		_, rErr := m.Reply("⚠️ <b>Telegram client unavailable.</b>", &telegram.SendOptions{ParseMode: "html"})
		return rErr
	}

	linkObj, err := p.appCtx.Client.GetChatInviteLink(chatID, &telegram.InviteLinkOptions{})
	if err != nil {
		_, rErr := m.Reply(fmt.Sprintf("❌ <b>Failed to generate invite link:</b> <code>%s</code>", commands.EscapeHTML(err.Error())), &telegram.SendOptions{ParseMode: "html"})
		return rErr
	}
	exp, ok := linkObj.(*telegram.ChatInviteExported)
	if !ok || exp == nil || exp.Link == "" {
		_, rErr := m.Reply("❌ <b>Could not extract exported invite link.</b>", &telegram.SendOptions{ParseMode: "html"})
		return rErr
	}

	_, rErr := m.Reply(fmt.Sprintf("🔗 <b>Invite Link for</b> <code>%d</code>:\n%s", chatID, exp.Link), &telegram.SendOptions{
		ParseMode:   "html",
		LinkPreview: false,
	})
	return rErr
}

// HandleAutoFilterToggle toggles global Auto-Filter search via /autofilter on|off.
func (p *Plugin) HandleAutoFilterToggle(m *telegram.NewMessage) error {
	if m == nil {
		return nil
	}
	if p.appCtx == nil || p.appCtx.Settings == nil {
		_, err := m.Reply("⚠️ <b>Settings service unavailable.</b>", &telegram.SendOptions{ParseMode: "html"})
		return err
	}

	fields := strings.Fields(strings.ToLower(m.Text()))
	if len(fields) < 2 {
		state := "ON ✅"
		if !p.appCtx.Settings.IsGlobalAutoFilterEnabled() {
			state = "OFF ❌"
		}
		_, err := m.Reply(fmt.Sprintf("ℹ️ <b>Global AutoFilter is currently:</b> <code>%s</code>\n\n<b>Usage:</b> <code>/autofilter on</code> or <code>/autofilter off</code>", state), &telegram.SendOptions{ParseMode: "html"})
		return err
	}

	var enabled bool
	switch fields[1] {
	case "on", "enable", "true", "1":
		enabled = true
	case "off", "disable", "false", "0":
		enabled = false
	default:
		_, err := m.Reply("💡 <b>Usage:</b> <code>/autofilter &lt;on|off&gt;</code>", &telegram.SendOptions{ParseMode: "html"})
		return err
	}

	if err := p.appCtx.Settings.SetGlobalAutoFilter(context.Background(), enabled); err != nil {
		_, rErr := m.Reply("❌ <b>Failed updating AutoFilter setting.</b>", &telegram.SendOptions{ParseMode: "html"})
		return rErr
	}
	label := "ENABLED ✅"
	if !enabled {
		label = "DISABLED ❌"
	}
	_, err := m.Reply(fmt.Sprintf("⚡ <b>Global AutoFilter is now %s</b>", label), &telegram.SendOptions{ParseMode: "html"})
	return err
}

// HandleClearCache clears in-memory search, suggestion, IMDb, and settings caches.
func (p *Plugin) HandleClearCache(m *telegram.NewMessage) error {
	if m == nil {
		return nil
	}
	p.clearSearchCaches()
	_, err := m.Reply("🧹 <b>All search, suggestion, IMDb, and settings caches cleared!</b>", &telegram.SendOptions{ParseMode: "html"})
	return err
}

// HandleDeleteFile deletes an indexed file by replying to a media message or passing a file_id.
func (p *Plugin) HandleDeleteFile(m *telegram.NewMessage) error {
	if m == nil {
		return nil
	}
	if p.appCtx == nil || p.appCtx.DB == nil {
		_, err := m.Reply("⚠️ <b>Database unavailable.</b>", &telegram.SendOptions{ParseMode: "html"})
		return err
	}

	var targetID string
	var label string

	if m.IsReply() {
		if reply, err := m.GetReplyMessage(); err == nil && reply != nil {
			if doc := channel.ExtractMediaFromMessage(reply); doc != nil && doc.FileID != "" {
				targetID = doc.FileID
				label = doc.FileName
			}
		}
	}

	if targetID == "" {
		fields := strings.Fields(m.Text())
		if len(fields) < 2 {
			_, err := m.Reply("💡 <b>Usage:</b> Reply to a media message with <code>/delete</code>, pass <code>/delete &lt;file_id&gt;</code>, or use <code>/deletefiles &lt;keyword&gt;</code> for keyword batch deletion.", &telegram.SendOptions{ParseMode: "html"})
			return err
		}
		targetID = strings.TrimSpace(fields[1])
		label = targetID
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	deleted, err := p.appCtx.DB.DeleteMedia(ctx, targetID)
	if err != nil {
		_, rErr := m.Reply(fmt.Sprintf("❌ <b>Delete failed:</b> <code>%s</code>", commands.EscapeHTML(err.Error())), &telegram.SendOptions{ParseMode: "html"})
		return rErr
	}
	p.clearSearchCaches()

	if deleted == 0 {
		_, err = m.Reply(fmt.Sprintf("⚠️ <b>No matching record found for</b> <code>%s</code>.", commands.EscapeHTML(label)), &telegram.SendOptions{ParseMode: "html"})
		return err
	}
	_, err = m.Reply(fmt.Sprintf("🗑️ <b>Deleted</b> <code>%s</code> (<code>%d</code> record removed across DBs).", commands.EscapeHTML(label), deleted), &telegram.SendOptions{ParseMode: "html"})
	return err
}

// HandleDeleteFiles prompts confirmation to delete all files matching a keyword.
func (p *Plugin) HandleDeleteFiles(m *telegram.NewMessage) error {
	if m == nil {
		return nil
	}
	fields := strings.Fields(m.Text())
	if len(fields) < 2 {
		_, err := m.Reply("💡 <b>Usage:</b> <code>/deletefiles &lt;keyword&gt;</code>\n\nDeletes indexed files matching the keyword across MongoDB and SQLite.", &telegram.SendOptions{ParseMode: "html"})
		return err
	}
	keyword := strings.TrimSpace(strings.TrimPrefix(m.Text(), fields[0]))
	if len(keyword) < 2 {
		_, err := m.Reply("⚠️ Keyword must be at least 2 characters.", &telegram.SendOptions{ParseMode: "html"})
		return err
	}

	tok := fmt.Sprintf("k%d", atomic.AddUint64(&p.seq, 1))
	if p.pendingDelete != nil {
		p.pendingDelete.Set(tok, keyword)
	}

	kb := telegram.NewKeyboard().
		AddRow(
			telegram.Button.Data("✅ Confirm Delete", fmt.Sprintf("delf#yes#%s", tok)).Danger(),
			telegram.Button.Data("❌ Cancel", fmt.Sprintf("delf#no#%s", tok)),
		).Build()

	_, err := m.Reply(
		fmt.Sprintf("⚠️ <b>Confirm Batch Deletion</b>\n\nAre you sure you want to delete ALL files matching:\n<code>%s</code>?", commands.EscapeHTML(keyword)),
		&telegram.SendOptions{
			ParseMode:   "html",
			ReplyMarkup: kb,
		},
	)
	return err
}

// HandleDeleteFilesCallback executes or cancels confirmed keyword batch deletion.
func (p *Plugin) HandleDeleteFilesCallback(cb *telegram.CallbackQuery) error {
	if cb == nil {
		return nil
	}
	if p.appCtx == nil || p.appCtx.Config == nil || !p.appCtx.Config.IsAdmin(cb.SenderID) {
		_, err := cb.Answer("⛔ Admin access required.", &telegram.CallbackOptions{Alert: true})
		return err
	}

	parts := strings.Split(cb.DataString(), "#")
	if len(parts) < 3 {
		return nil
	}
	action, tok := parts[1], parts[2]
	if action == "no" {
		if p.pendingDelete != nil {
			p.pendingDelete.Delete(tok)
		}
		_, _ = cb.Edit("❌ <b>Batch deletion cancelled.</b>", &telegram.SendOptions{ParseMode: "html"})
		_, _ = cb.Answer("Cancelled")
		return nil
	}

	keyword := ""
	if p.pendingDelete != nil {
		if val, ok := p.pendingDelete.Get(tok); ok {
			keyword = val
			p.pendingDelete.Delete(tok)
		}
	}
	if keyword == "" {
		_, _ = cb.Answer("⚠️ Confirmation expired.", &telegram.CallbackOptions{Alert: true})
		return nil
	}
	if p.appCtx.DB == nil {
		_, _ = cb.Answer("⚠️ Database unavailable.", &telegram.CallbackOptions{Alert: true})
		return nil
	}

	_, _ = cb.Edit(fmt.Sprintf("⏳ Deleting files matching <code>%s</code>...", commands.EscapeHTML(keyword)), &telegram.SendOptions{ParseMode: "html"})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	deleted, err := p.appCtx.DB.DeleteMediaByKeyword(ctx, keyword)
	if err != nil {
		_, _ = cb.Edit(fmt.Sprintf("❌ <b>Deletion failed:</b> <code>%s</code>", commands.EscapeHTML(err.Error())), &telegram.SendOptions{ParseMode: "html"})
		return nil
	}
	p.clearSearchCaches()
	_, _ = cb.Edit(fmt.Sprintf("🗑️ <b>Deleted %d files</b> matching <code>%s</code>.", deleted, commands.EscapeHTML(keyword)), &telegram.SendOptions{ParseMode: "html"})
	_, _ = cb.Answer("Deleted")
	return nil
}

// HandleDeleteDuplicates scans and removes duplicate (file_name, file_size) entries.
func (p *Plugin) HandleDeleteDuplicates(m *telegram.NewMessage) error {
	if m == nil {
		return nil
	}
	if p.appCtx == nil || p.appCtx.DB == nil {
		_, err := m.Reply("⚠️ <b>Database unavailable.</b>", &telegram.SendOptions{ParseMode: "html"})
		return err
	}

	statusMsg, _ := m.Reply("🔍 <b>Scanning for duplicate files by name & size...</b>", &telegram.SendOptions{ParseMode: "html"})

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	removed, err := p.appCtx.DB.DeleteDuplicateMedia(ctx)
	if err != nil {
		text := fmt.Sprintf("❌ <b>Duplicate cleanup error:</b> <code>%s</code>", commands.EscapeHTML(err.Error()))
		if statusMsg != nil {
			_, _ = statusMsg.Edit(text, &telegram.SendOptions{ParseMode: "html"})
			return nil
		}
		_, rErr := m.Reply(text, &telegram.SendOptions{ParseMode: "html"})
		return rErr
	}
	p.clearSearchCaches()

	text := fmt.Sprintf("✅ <b>Duplicate Cleanup Complete!</b>\n\n• <b>Duplicates Removed:</b> <code>%d</code>", removed)
	if statusMsg != nil {
		_, _ = statusMsg.Edit(text, &telegram.SendOptions{ParseMode: "html"})
		return nil
	}
	_, err = m.Reply(text, &telegram.SendOptions{ParseMode: "html"})
	return err
}

// HandleID displays Telegram IDs for user, chat, message, and replied user/media.
func (p *Plugin) HandleID(m *telegram.NewMessage) error {
	if m == nil {
		return nil
	}

	userID := m.SenderID()
	if userID == 0 && m.Sender != nil {
		userID = m.Sender.ID
	}
	chatID := m.ChatID()

	var sb strings.Builder
	sb.WriteString("🆔 <b>Telegram ID Information</b>\n\n")
	sb.WriteString(fmt.Sprintf("• <b>Your User ID:</b> <code>%d</code>\n", userID))
	sb.WriteString(fmt.Sprintf("• <b>Chat ID:</b> <code>%d</code>\n", chatID))
	sb.WriteString(fmt.Sprintf("• <b>Message ID:</b> <code>%d</code>\n", m.ID))

	if m.IsReply() {
		if reply, err := m.GetReplyMessage(); err == nil && reply != nil {
			rUserID := reply.SenderID()
			if rUserID == 0 && reply.Sender != nil {
				rUserID = reply.Sender.ID
			}
			if rUserID != 0 {
				sb.WriteString(fmt.Sprintf("• <b>Replied User ID:</b> <code>%d</code>\n", rUserID))
			}
			if doc := channel.ExtractMediaFromMessage(reply); doc != nil && doc.FileID != "" {
				sb.WriteString(fmt.Sprintf("• <b>Replied File ID:</b> <code>%s</code>\n", commands.EscapeHTML(doc.FileID)))
			}
		}
	}

	_, err := m.Reply(sb.String(), &telegram.SendOptions{ParseMode: "html"})
	return err
}
