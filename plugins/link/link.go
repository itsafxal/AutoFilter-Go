package link

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/amarnathcjd/gogram/telegram"
	"github.com/itsafxal/AutoFilter-Go/internal/commands"
	"github.com/itsafxal/AutoFilter-Go/internal/delivery"
	"github.com/itsafxal/AutoFilter-Go/internal/plugins"
	"github.com/itsafxal/AutoFilter-Go/plugins/channel"
)

// Plugin implements /link and /plink commands to generate shareable deep-links for individual media files.
type Plugin struct {
	appCtx *plugins.AppContext
}

// New creates a new link plugin instance.
func New(appCtx *plugins.AppContext) *Plugin {
	return &Plugin{appCtx: appCtx}
}

// Name returns the unique plugin name.
func (p *Plugin) Name() string {
	return "link"
}

// Commands returns /link and /plink command definitions.
func (p *Plugin) Commands() []plugins.CommandDefinition {
	return []plugins.CommandDefinition{
		{
			Name:        "link",
			Description: "Generate a shareable download link for the replied media file",
			Usage:       "/link (reply to media)",
			Category:    "File & Media",
			AdminOnly:   false,
			Handler:     p.HandleLink,
		},
		{
			Name:        "plink",
			Description: "Generate a forward-protected download link for the replied media file",
			Usage:       "/plink (reply to media)",
			Category:    "File & Media",
			AdminOnly:   false,
			Handler:     p.HandleProtectLink,
		},
	}
}

// HandleLink generates a standard file_<id> deep-link.
func (p *Plugin) HandleLink(m *telegram.NewMessage) error {
	return p.generateFileLink(m, false)
}

// HandleProtectLink generates a forward-protected filep_<id> deep-link.
func (p *Plugin) HandleProtectLink(m *telegram.NewMessage) error {
	return p.generateFileLink(m, true)
}

func (p *Plugin) botUsername() string {
	if p.appCtx != nil {
		if p.appCtx.BotUser != nil && strings.TrimSpace(p.appCtx.BotUser.Username) != "" {
			return strings.TrimSpace(p.appCtx.BotUser.Username)
		}
		if p.appCtx.Client != nil {
			if me, err := p.appCtx.Client.GetMe(); err == nil && me != nil && strings.TrimSpace(me.Username) != "" {
				return strings.TrimSpace(me.Username)
			}
		}
	}
	return ""
}

func (p *Plugin) generateFileLink(m *telegram.NewMessage, protectContent bool) error {
	if m == nil {
		return nil
	}
	if !m.IsReply() {
		_, err := m.Reply("💡 <b>Usage:</b> Reply to a document, video, or audio message with <code>/link</code> or <code>/plink</code>.", &telegram.SendOptions{
			ParseMode: "html",
		})
		return err
	}

	reply, err := m.GetReplyMessage()
	if err != nil || reply == nil {
		_, rErr := m.Reply("⚠️ <b>Could not read the replied message.</b>", &telegram.SendOptions{ParseMode: "html"})
		return rErr
	}

	doc := channel.ExtractMediaFromMessage(reply)
	if doc == nil || doc.FileID == "" {
		_, rErr := m.Reply("⚠️ <b>Replied message does not contain supported media (document/video/audio).</b>", &telegram.SendOptions{
			ParseMode: "html",
		})
		return rErr
	}

	if p.appCtx != nil && p.appCtx.DB != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		exists, _ := p.appCtx.DB.CheckMediaExistsByDoc(ctx, *doc)
		if !exists {
			_, _ = p.appCtx.DB.SaveMediaLiveAlternating(ctx, *doc)
		}
		cancel()
	}

	botUser := p.botUsername()
	if botUser == "" {
		_, rErr := m.Reply("⚠️ <b>Bot username unavailable; cannot build deep-link.</b>", &telegram.SendOptions{ParseMode: "html"})
		return rErr
	}

	prefix := "file_"
	modeLabel := "Shareable Link"
	if protectContent {
		prefix = "filep_"
		modeLabel = "Protected Link"
	}

	tok := delivery.RegisterShortFileToken(doc.FileID)
	url := fmt.Sprintf("https://t.me/%s?start=%s%s", botUser, prefix, tok)

	kb := telegram.NewKeyboard().
		AddRow(telegram.Button.URL("📥 Open Download Link", url)).
		Build()

	_, rErr := m.Reply(
		fmt.Sprintf(
			"🔗 <b>%s Generated!</b>\n\n"+
				"📁 <b>File:</b> <code>%s</code>\n"+
				"📦 <b>Size:</b> <code>%s</code>\n\n"+
				"<code>%s</code>",
			modeLabel,
			commands.EscapeHTML(doc.FileName),
			commands.EscapeHTML(doc.Size),
			url,
		),
		&telegram.SendOptions{
			ParseMode:   "html",
			ReplyMarkup: kb,
			LinkPreview: false,
		},
	)
	return rErr
}
