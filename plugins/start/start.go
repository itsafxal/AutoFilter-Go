package start

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/amarnathcjd/gogram/telegram"
	"github.com/itsafxal/AutoFilter-Go/internal/batch"
	"github.com/itsafxal/AutoFilter-Go/internal/commands"
	"github.com/itsafxal/AutoFilter-Go/internal/delivery"
	"github.com/itsafxal/AutoFilter-Go/internal/oldbot"
	"github.com/itsafxal/AutoFilter-Go/internal/plugins"
)

// Plugin implements the /start command plugin and interactive menu navigation.
type Plugin struct {
	appCtx               *plugins.AppContext
	startPicMu           sync.RWMutex
	cachedStartPicSource string
	cachedStartPicFileID string
}

// New creates a new start plugin instance.
func New(appCtx *plugins.AppContext) *Plugin {
	return &Plugin{appCtx: appCtx}
}

func (p *Plugin) getCachedStartPicMedia(source string) any {
	if p == nil || source == "" {
		return nil
	}
	p.startPicMu.RLock()
	cachedSrc := p.cachedStartPicSource
	cachedFID := p.cachedStartPicFileID
	p.startPicMu.RUnlock()

	if cachedSrc != source || cachedFID == "" {
		return nil
	}
	media, err := delivery.ResolveInputMedia(cachedFID, "")
	if err != nil || media == nil {
		return nil
	}
	return media
}

func (p *Plugin) storeCachedStartPicMedia(source string, sent *telegram.NewMessage) {
	if p == nil || source == "" || sent == nil {
		return
	}
	rawMedia := sent.Media()
	if rawMedia == nil {
		return
	}
	fid := telegram.PackBotFileID(rawMedia)
	if fid == "" {
		return
	}
	if _, err := delivery.ResolveInputMedia(fid, ""); err != nil {
		return
	}
	p.startPicMu.Lock()
	p.cachedStartPicSource = source
	p.cachedStartPicFileID = fid
	p.startPicMu.Unlock()
}

func (p *Plugin) clearCachedStartPicMedia(source string) {
	if p == nil {
		return
	}
	p.startPicMu.Lock()
	if p.cachedStartPicSource == source {
		p.cachedStartPicSource = ""
		p.cachedStartPicFileID = ""
	}
	p.startPicMu.Unlock()
}

func (p *Plugin) persistUserAsync(userID int64, user *telegram.UserObj) {
	if userID <= 0 || p == nil || p.appCtx == nil || p.appCtx.DB == nil || p.appCtx.DB.UserRepo() == nil {
		return
	}
	userName := ""
	if user != nil {
		userName = user.FirstName
		if user.LastName != "" {
			userName = strings.TrimSpace(userName + " " + user.LastName)
		}
	}
	if userName == "" {
		userName = "User"
	}
	repo := p.appCtx.DB.UserRepo()
	go func(id int64, name string) {
		defer func() { _ = recover() }()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = repo.AddUser(ctx, id, name)
	}(userID, userName)
}

func (p *Plugin) persistGroupAsync(chatID int64, chatTitle string) {
	if chatID == 0 || p == nil || p.appCtx == nil || p.appCtx.DB == nil || p.appCtx.DB.GroupRepo() == nil {
		return
	}
	repo := p.appCtx.DB.GroupRepo()
	go func(id int64, title string) {
		defer func() { _ = recover() }()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = repo.AddGroup(ctx, id, title)
	}(chatID, chatTitle)
}

// Name returns the unique plugin name.
func (p *Plugin) Name() string {
	return "start"
}

// Commands returns the command definitions for the start plugin.
func (p *Plugin) Commands() []plugins.CommandDefinition {
	return []plugins.CommandDefinition{
		{
			Name:        "start",
			Description: "Start the bot and get welcome guide or process deep-link",
			Usage:       "/start [payload]",
			Category:    "General",
			Handler:     p.HandleStart,
		},
	}
}

// CallbackHandlers registers interactive callback query handlers for start menu navigation.
func (p *Plugin) CallbackHandlers() []plugins.CallbackDefinition {
	return []plugins.CallbackDefinition{
		{Prefix: "start_help", Handler: p.HandleHelpCallback},
		{Prefix: "start_about", Handler: p.HandleAboutCallback},
		{Prefix: "start_home", Handler: p.HandleHomeCallback},
		{Prefix: "help", Handler: p.HandleHelpCallback},
		{Prefix: "about", Handler: p.HandleAboutCallback},
		{Prefix: "close_data", Handler: p.HandleCloseCallback},
	}
}

func (p *Plugin) buildWelcomeContent(user *telegram.UserObj, botUsername string) (string, *telegram.ReplyInlineMarkup) {
	userMention := "friend"
	if user != nil {
		if user.FirstName != "" {
			userMention = fmt.Sprintf("<a href=\"tg://user?id=%d\">%s</a>", user.ID, commands.EscapeHTML(user.FirstName))
		} else if user.Username != "" {
			userMention = "@" + commands.EscapeHTML(user.Username)
		}
	}

	welcomeText := fmt.Sprintf(
		"👋 𝙃𝙚𝙮 𝙩𝙝𝙚𝙧𝙚, %s!\n\n"+
			"𝙄'𝙢 𝙮𝙤𝙪𝙧 𝙖𝙪𝙩𝙤-𝙛𝙞𝙡𝙩𝙚𝙧 𝙗𝙤𝙩 – 𝙖𝙙𝙫𝙖𝙣𝙘𝙚𝙙, 𝙥𝙤𝙬𝙚𝙧𝙛𝙪𝙡, 𝙖𝙣𝙙 𝙙𝙚𝙨𝙞𝙜𝙣𝙚𝙙 𝙩𝙤 𝙢𝙖𝙠𝙚 𝙮𝙤𝙪𝙧 𝙜𝙧𝙤𝙪𝙥𝙨 𝙩𝙤 𝙢𝙤𝙫𝙞𝙚 𝙧𝙚𝙦𝙪𝙚𝙨𝙩 𝙜𝙧𝙤𝙪𝙥!\n\n"+
			"𝙇𝙚𝙩'𝙨 𝙜𝙚𝙩 𝙨𝙩𝙖𝙧𝙩𝙚𝙙! 🚀",
		userMention,
	)

	replyMarkup := telegram.NewKeyboard().
		AddRow(telegram.Button.URL("➕ ᴀᴅᴅ ᴍᴇ ᴛᴏ ʏᴏᴜʀ ɢʀᴏᴜᴘ ➕", fmt.Sprintf("https://t.me/%s?startgroup=true", botUsername))).
		AddRow(
			telegram.Button.Data("ℹ️ ʜᴇʟᴘ", "start_help"),
			telegram.Button.Data("✨ ᴀʙᴏᴜᴛ", "start_about"),
		).
		Build()

	return welcomeText, replyMarkup
}

func (p *Plugin) buildHelpContent() (string, *telegram.ReplyInlineMarkup) {
	helpText := "<b>Iᴛ ɪs ᴇᴀsʏ ᴛᴏ ᴜsᴇ ᴍᴇ Jᴜsᴛ ᴀᴅᴅ ᴍᴇ ᴛᴏ ʏᴏᴜʀ ɢʀᴏᴜᴘ ᴏʀ Sᴇᴀʀᴄʜ ʏᴏᴜʀ ᴍᴏᴠɪᴇs ᴏɴ ʙᴏᴛ ᴘᴍ (Hᴇʀᴇ) 😉\n\n" +
		"<blockquote><u>Sᴏᴍᴇ Oғ Mʏ  Cᴏᴍᴍᴀɴᴅs</u>\n" +
		"‣/latest - Gᴇᴛ ʟɪsᴛ ᴏғ ʟᴀᴛᴇsᴛ ᴍᴏᴠɪᴇs ʙʏ ʟᴀɴɢᴜᴀɢᴇ\n" +
		"‣/request &lt;movie name&gt; - Rᴇᴏ̨ᴜᴇsᴛ ᴀ ᴍᴏᴠɪᴇ ғʀᴏᴍ ᴀᴅᴍɪɴs\n" +
		"‣/info - Fᴇᴛᴄʜ ᴅᴇᴛᴀɪʟᴇᴅ ɪɴғᴏ & IDs (ʀᴇᴘʟʏ, @ᴜsᴇʀɴᴀᴍᴇ, ᴏʀ ID)\n" +
		"‣/ping - Cʜᴇᴄᴋ Sᴇʀᴠᴇʀ ᴘɪɴɢ\n" +
		"‣/broadcast - Rᴇᴘʟʏ ᴛᴏ ᴀ ᴍᴇssᴀɢᴇ ᴛᴏ sᴇɴᴅ ᴛʜᴀᴛ ᴛᴏ ᴀʟʟ ʙᴏᴛ ᴜsᴇʀs (ᴀᴅᴍɪɴ ᴏɴʟʏ)</blockquote></b>"

	replyMarkup := telegram.NewKeyboard().
		AddRow(
			telegram.Button.Data("✨ ᴀʙᴏᴜᴛ", "start_about"),
			telegram.Button.Data("🏠 ʜᴏᴍᴇ", "start_home"),
		).
		Build()

	return helpText, replyMarkup
}

func (p *Plugin) buildAboutContent() (string, *telegram.ReplyInlineMarkup) {
	botName := "AutoFilter Bot"
	botUsername := "bot"
	if p.appCtx != nil && p.appCtx.BotUser != nil {
		if p.appCtx.BotUser.FirstName != "" {
			botName = commands.EscapeHTML(p.appCtx.BotUser.FirstName)
		}
		if p.appCtx.BotUser.Username != "" {
			botUsername = strings.TrimPrefix(commands.EscapeHTML(p.appCtx.BotUser.Username), "@")
		}
	}

	tgSettings := "tg://" + "settings"
	aboutText := fmt.Sprintf(
		"<blockquote><b>\n"+
			"‣ ᴍʏ ɴᴀᴍᴇ : <a href='https://t.me/%s'>%s</a>\n"+
			"‣ ᴄʀᴇᴀᴛᴏʀ : <a href='%s'>ᴛʜɪs ᴘᴇʀsᴏɴ</a>\n"+
			"‣ ᴅᴇᴠᴇʟᴏᴘᴇʀ : <a href='https://cybertg.vercel.app'>ᴄʏʙᴇʀ ᠰ ᴛɢ</a>\n"+
			"‣ ʟɪʙʀᴀʀʏ : <a href='https://www.gogram.sbs/'>ɢᴏɢʀᴀᴍ</a>\n"+
			"‣ ʟᴀɴɢᴜᴀɢᴇ : <a href='https://go.dev/'>Go </a>\n"+
			"‣ ᴅᴀᴛᴀ ʙᴀsᴇ : <a href='https://www.mongodb.com/'>ᴍᴏɴɢᴏ ᴅʙ</a>\n"+
			"‣ ʙᴏᴛ sᴇʀᴠᴇʀ : <a href='https://t.me/quickfastt'>ǫᴜɪᴄᴋ ꜰᴀsᴛ</a></b></blockquote>",
		botUsername,
		botName,
		tgSettings,
	)

	replyMarkup := telegram.NewKeyboard().
		AddRow(
			telegram.Button.Data("ℹ️ ʜᴇʟᴘ", "start_help"),
			telegram.Button.Data("🏠 ʜᴏᴍᴇ", "start_home"),
		).
		Build()

	return aboutText, replyMarkup
}

// HandleHelpCallback renders the Help view in-place.
func (p *Plugin) HandleHelpCallback(cb *telegram.CallbackQuery) error {
	if cb == nil {
		return nil
	}
	text, markup := p.buildHelpContent()
	_, _ = cb.Edit(text, &telegram.SendOptions{
		ParseMode:   "html",
		ReplyMarkup: markup,
	})
	_, err := cb.Answer("")
	return err
}

// HandleAboutCallback renders the About view in-place.
func (p *Plugin) HandleAboutCallback(cb *telegram.CallbackQuery) error {
	if cb == nil {
		return nil
	}
	text, markup := p.buildAboutContent()
	_, _ = cb.Edit(text, &telegram.SendOptions{
		ParseMode:   "html",
		ReplyMarkup: markup,
	})
	_, err := cb.Answer("")
	return err
}

// HandleHomeCallback renders the Start welcome view in-place.
func (p *Plugin) HandleHomeCallback(cb *telegram.CallbackQuery) error {
	if cb == nil {
		return nil
	}
	botUsername := "bot"
	if p.appCtx != nil && p.appCtx.BotUser != nil && p.appCtx.BotUser.Username != "" {
		botUsername = p.appCtx.BotUser.Username
	}
	text, markup := p.buildWelcomeContent(cb.Sender, botUsername)
	_, _ = cb.Edit(text, &telegram.SendOptions{
		ParseMode:   "html",
		ReplyMarkup: markup,
	})
	_, err := cb.Answer("")
	return err
}

// HandleCloseCallback deletes the menu message.
func (p *Plugin) HandleCloseCallback(cb *telegram.CallbackQuery) error {
	if cb != nil {
		_, _ = cb.Delete()
		_, _ = cb.Answer("")
	}
	return nil
}

func (p *Plugin) isMaintenanceMode() bool {
	return p.appCtx != nil && p.appCtx.Config != nil && p.appCtx.Config.MaintenanceMode
}

// HandleStart handles the /start command in private and group chats.
func (p *Plugin) HandleStart(m *telegram.NewMessage) error {
	botUsername := "bot"
	if p.appCtx != nil && p.appCtx.BotUser != nil && p.appCtx.BotUser.Username != "" {
		botUsername = p.appCtx.BotUser.Username
	}

	// Ignore broadcast channels completely
	if m.IsChannel() || m.IsChannelPost() {
		return nil
	}

	// Handle Group and Supergroup chats
	if m.IsGroup() {
		if p.isMaintenanceMode() {
			var userID int64
			if m.Sender != nil && m.Sender.ID != 0 {
				userID = m.Sender.ID
			} else {
				userID = m.SenderID()
			}
			if userID == 0 {
				userID = m.ChatID()
			}
			isAdmin := p.appCtx != nil && p.appCtx.Config != nil && p.appCtx.Config.IsAdmin(userID)
			if !isAdmin {
				return nil
			}
		}

		chatTitle := "Chat"
		if m.Channel != nil && m.Channel.Title != "" {
			chatTitle = m.Channel.Title
		} else if m.Chat != nil && m.Chat.Title != "" {
			chatTitle = m.Chat.Title
		}
		p.persistGroupAsync(m.ChatID(), chatTitle)
		escapedTitle := commands.EscapeHTML(chatTitle)
		text := fmt.Sprintf(
			"👋 <b>Hey there!</b>\n\n"+
				"I'm ready to serve <b>%s</b>!\n\n"+
				"Use /cmds to view available commands.",
			escapedTitle,
		)

		replyMarkup := telegram.NewKeyboard().
			AddRow(telegram.Button.URL("➜ ᴀᴅᴅ ᴍᴇ ᴛᴏ ʏᴏᴜʀ ɢʀᴏᴜᴘ ➜", fmt.Sprintf("https://t.me/%s?startgroup=true", botUsername))).
			AddRow(telegram.Button.URL("✜ ᴄᴏᴍᴍᴀɴᴅs", fmt.Sprintf("https://t.me/%s?start=help", botUsername))).
			Build()

		_, err := m.Reply(text, &telegram.SendOptions{
			ParseMode:   "html",
			ReplyMarkup: replyMarkup,
		})
		if err != nil && isPeerCacheError(err) {
			plugins.RefreshPeerCache(m)
			_, err = m.Reply(text, &telegram.SendOptions{
				ParseMode:   "html",
				ReplyMarkup: replyMarkup,
			})
		}
		return err
	}

	// Handle Private chats
	user := m.Sender
	if (user == nil || user.ID == 0) && m.Client != nil {
		if sender, err := m.GetSender(); err == nil && sender != nil && sender.ID != 0 {
			user = sender
			m.Sender = sender
		}
	}
	var privateUserID int64
	if user != nil && user.ID != 0 {
		privateUserID = user.ID
	} else {
		privateUserID = m.SenderID()
		if privateUserID == 0 {
			privateUserID = m.ChatID()
		}
	}

	p.persistUserAsync(privateUserID, user)

	args := strings.Fields(m.Text())
	payloadRes := commands.ValidateStartPayload(args)

	if payloadRes.HasPayload {
		if !payloadRes.IsValid {
			_, err := m.Reply(fmt.Sprintf("⚠️ <b>Invalid Start Payload:</b> %s", commands.EscapeHTML(payloadRes.ErrorReason)), &telegram.SendOptions{
				ParseMode: "html",
			})
			return err
		}

		payload := payloadRes.Payload

		// 1. Help/commands deep link
		if payload == "help" {
			text, markup := p.buildHelpContent()
			_, err := m.Reply(text, &telegram.SendOptions{
				ParseMode:   "html",
				ReplyMarkup: markup,
			})
			return err
		}

		// 2. About deep link
		if payload == "about" {
			text, markup := p.buildAboutContent()
			_, err := m.Reply(text, &telegram.SendOptions{
				ParseMode:   "html",
				ReplyMarkup: markup,
			})
			return err
		}

		// 3. Welcome redirect from old bots
		if payload == "from_oldbot" || strings.HasPrefix(payload, "from_") {
			welcomeText := fmt.Sprintf(
				"👋 <b>Welcome to our Main Bot!</b>\n\n" +
					"🎉 You have successfully switched from our old bot!\n\n" +
					"✨ <b>Here you can enjoy:</b>\n" +
					"• 🌐 Multi-language filters (Malayalam, Tamil, English, Hindi, Telugu, Kannada, Multi)\n" +
					"• 🎞 Quality filters (480p, 720p, 1080p, 4K)\n" +
					"• ⚡ Ultra-fast direct download links\n" +
					"• 📦 Auto-deleting links for storage safety\n\n" +
					"💡 <i>Send any movie or series title now to start searching!</i>",
			)
			_, replyMarkup := p.buildWelcomeContent(user, botUsername)
			_, err := m.Reply(welcomeText, &telegram.SendOptions{
				ParseMode:   "html",
				ReplyMarkup: replyMarkup,
			})
			return err
		}

		// 4. Search deep-link from old bots or external buttons (q_<b64> or search_<query>)
		if query, ok := oldbot.DecodeSearchDeepLinkPayload(payload); ok && query != "" {
			var userID int64
			if user != nil && user.ID != 0 {
				userID = user.ID
			} else {
				userID = m.SenderID()
				if userID == 0 {
					userID = m.ChatID()
				}
			}

			// Force Subscribe Verification Flow if enabled
			if p.appCtx != nil && p.appCtx.FSub != nil {
				isAdmin := false
				if p.appCtx.Config != nil {
					isAdmin = p.appCtx.Config.IsAdmin(userID) || p.appCtx.Config.IsOwner(userID)
				}

				if !isAdmin {
					markup, unjoined := p.appCtx.FSub.BuildDynamicFSubKeyboard(context.Background(), p.appCtx.Client, userID, payload)
					if len(unjoined) > 0 && markup != nil {
						promptMsg, err := m.Reply("<b>Pʟᴇᴀꜱᴇ Jᴏɪɴ Oᴜʀ Cʜᴀɴɴᴇʟs Tᴏ Gᴇᴛ Yᴏᴜʀ Rᴇǫᴜᴇꜱᴛᴇᴅ Mᴏᴠɪᴇ Fɪʟᴇ 🚀</b>", &telegram.SendOptions{
							ParseMode:   "html",
							ReplyMarkup: markup,
						})
						if err != nil {
							return err
						}

						var promptMsgID int32
						if promptMsg != nil {
							promptMsgID = promptMsg.ID
						}

						checkSuccess := p.appCtx.FSub.CheckLoopSubDynamic(context.Background(), p.appCtx.Client, userID, m.ChatID(), promptMsgID, payload, unjoined...)
						if checkSuccess {
							if p.appCtx.Client != nil && promptMsgID != 0 {
								_, _ = p.appCtx.Client.DeleteMessages(m.ChatID(), []int32{promptMsgID})
							}
						} else {
							return nil
						}
					}
				}
			}

			// Execute search through autofilter plugin
			if p.appCtx != nil && p.appCtx.Registry != nil {
				if plug := p.appCtx.Registry.GetPlugin("autofilter"); plug != nil {
					if af, ok := plug.(interface {
						ExecuteSearch(m *telegram.NewMessage, query string) error
					}); ok {
						return af.ExecuteSearch(m, query)
					}
				}
			}
		}

		// 5. Named Batch deep link: batch_<id>
		if strings.HasPrefix(payload, "batch_") {
			batchID := strings.TrimPrefix(payload, "batch_")
			return p.deliverBatch(m, user, batchID)
		}

		// 6. Media delivery deep link: file_<id>, filep_<id>, or direct file ID
		if p.appCtx != nil && p.appCtx.Delivery != nil {
			var fileID string
			protectContent := false

			if strings.HasPrefix(payload, "filep_") {
				fileID = strings.TrimPrefix(payload, "filep_")
				protectContent = true
			} else if strings.HasPrefix(payload, "file_") {
				fileID = strings.TrimPrefix(payload, "file_")
			} else if payload != "subscribe" && payload != "error" && payload != "okay" {
				fileID = payload
			}

			if fileID != "" {
				var userID int64
				if user != nil && user.ID != 0 {
					userID = user.ID
				} else {
					userID = m.SenderID()
					if userID == 0 {
						userID = m.ChatID()
					}
				}

				if p.isMaintenanceMode() {
					isAdmin := p.appCtx != nil && p.appCtx.Config != nil && p.appCtx.Config.IsAdmin(userID)
					if !isAdmin {
						welcomeText, replyMarkup := p.buildWelcomeContent(user, botUsername)
						_, err := m.Reply("⚠️ <b>Bot is currently under maintenance. File delivery is temporarily paused.</b>\n\n"+welcomeText, &telegram.SendOptions{
							ParseMode:   "html",
							ReplyMarkup: replyMarkup,
						})
						return err
					}
				}

				// Force Subscribe Verification Flow matching legacy TGxCyberBot
				if p.appCtx != nil && p.appCtx.FSub != nil {
					isAdmin := false
					if p.appCtx.Config != nil {
						isAdmin = p.appCtx.Config.IsAdmin(userID) || p.appCtx.Config.IsOwner(userID)
					}

					if !isAdmin {
						markup, unjoined := p.appCtx.FSub.BuildDynamicFSubKeyboard(context.Background(), p.appCtx.Client, userID, payload)
						if len(unjoined) > 0 && markup != nil {
							promptMsg, err := m.Reply("<b>Pʟᴇᴀꜱᴇ Jᴏɪɴ Oᴜʀ Cʜᴀɴɴᴇʟs Tᴏ Gᴇᴛ Yᴏᴜʀ Rᴇǫᴜᴇꜱᴛᴇᴅ Mᴏᴠɪᴇ Fɪʟᴇ 🚀</b>", &telegram.SendOptions{
								ParseMode:   "html",
								ReplyMarkup: markup,
							})
							if err != nil {
								return err
							}

							var promptMsgID int32
							if promptMsg != nil {
								promptMsgID = promptMsg.ID
							}

							// Seamless refresh background loop: dynamically updates markup & auto-delivers once joined without needing a Try Again button
							checkSuccess := p.appCtx.FSub.CheckLoopSubDynamic(context.Background(), p.appCtx.Client, userID, m.ChatID(), promptMsgID, payload, unjoined...)
							if checkSuccess {
								if p.appCtx.Client != nil && promptMsgID != 0 {
									_, _ = p.appCtx.Client.DeleteMessages(m.ChatID(), []int32{promptMsgID})
								}
							} else {
								// User hasn't joined within the verification window; stop delivery
								return nil
							}
						}
					}
				}

				var recipientPeer telegram.InputPeer = m.Peer
				if recipientPeer == nil && user != nil && user.ID != 0 {
					recipientPeer = &telegram.InputPeerUser{
						UserID:     user.ID,
						AccessHash: user.AccessHash,
					}
				}

				opts := delivery.DeliveryOptions{
					UserID:         userID,
					ProtectContent: protectContent,
					RecipientPeer:  recipientPeer,
				}

				res, err := p.appCtx.Delivery.Deliver(context.Background(), m.ChatID(), fileID, opts)
				if err == nil {
					if res != nil && res.MessageID != 0 && p.appCtx != nil && p.appCtx.AutoDelete != nil {
						_ = p.appCtx.AutoDelete.ScheduleFileDelete(m.ChatID(), int32(res.MessageID))
					}
					return nil
				}

				// Safe user-friendly error messages without internal data exposure
				if errors.Is(err, delivery.ErrMediaNotFound) {
					_, replyErr := m.Reply("⚠️ <b>File not found or has been removed.</b>", &telegram.SendOptions{ParseMode: "html"})
					return replyErr
				}
				if errors.Is(err, delivery.ErrUserBanned) {
					_, replyErr := m.Reply("⛔ <b>Access Denied:</b> Your account is suspended from receiving files.", &telegram.SendOptions{ParseMode: "html"})
					return replyErr
				}
				if errors.Is(err, delivery.ErrChatDisabled) {
					_, replyErr := m.Reply("⛔ <b>Access Denied:</b> This chat is disabled for media delivery.", &telegram.SendOptions{ParseMode: "html"})
					return replyErr
				}
				if errors.Is(err, delivery.ErrDuplicateRequest) {
					_, replyErr := m.Reply("⏳ <b>Please wait:</b> A delivery request for this file is already in progress.", &telegram.SendOptions{ParseMode: "html"})
					return replyErr
				}
				if errors.Is(err, delivery.ErrRateLimited) {
					_, replyErr := m.Reply("⚠️ <b>Flood Control:</b> Telegram rate limit reached. Please wait a moment before trying again.", &telegram.SendOptions{ParseMode: "html"})
					return replyErr
				}
				if errors.Is(err, delivery.ErrBlockedByUser) {
					return nil
				}

				_, replyErr := m.Reply("❌ <b>Delivery Error:</b> Failed to deliver requested file. Please try again later.", &telegram.SendOptions{ParseMode: "html"})
				return replyErr
			}
		}

		// Fallback for non-file payload
		text := fmt.Sprintf(
			"📦 <b>Deep-Link Payload Received:</b> <code>%s</code>\n\n"+
				"ℹ️ <i>Use /cmds to view available commands.</i>",
			commands.EscapeHTML(payloadRes.Payload),
		)
		_, err := m.Reply(text, &telegram.SendOptions{
			ParseMode: "html",
		})
		return err
	}

	// Standard private welcome with 3 buttons: Add Me To Group, Help, About
	welcomeText, replyMarkup := p.buildWelcomeContent(user, botUsername)

	sentMsg, err := p.sendWelcomeReply(m, privateUserID, welcomeText, replyMarkup)
	if err == nil && sentMsg != nil && p.appCtx != nil && p.appCtx.AutoDelete != nil {
		_ = p.appCtx.AutoDelete.TrackSentMessage(sentMsg.ChatID(), sentMsg.ID, "start")
	}
	return err
}

func isPeerCacheError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "missing from cache") ||
		strings.Contains(msg, "PEER_ID_INVALID") ||
		strings.Contains(msg, "USER_ID_INVALID")
}

func (p *Plugin) resolveStartPicSource() string {
	startPic := ""
	if p.appCtx != nil && p.appCtx.Config != nil && p.appCtx.Config.StartPic != "" {
		startPic = p.appCtx.Config.StartPic
	}
	if startPic == "" {
		if _, err := os.Stat("assets/start.jpg"); err == nil {
			startPic = "assets/start.jpg"
		}
	}
	return startPic
}

func (p *Plugin) sendWelcomeReply(m *telegram.NewMessage, privateUserID int64, welcomeText string, replyMarkup *telegram.ReplyInlineMarkup) (*telegram.NewMessage, error) {
	startPic := p.resolveStartPicSource()
	var sentMsg *telegram.NewMessage
	var err error
	peerRefreshed := false

	tryMedia := func(markup *telegram.ReplyInlineMarkup) (*telegram.NewMessage, error) {
		if startPic == "" {
			return nil, errors.New("no start pic")
		}
		opts := &telegram.MediaOptions{
			Caption:     welcomeText,
			ParseMode:   "html",
			ReplyMarkup: markup,
		}
		if cached := p.getCachedStartPicMedia(startPic); cached != nil {
			msg, mErr := m.ReplyMedia(cached, opts)
			if mErr == nil && msg != nil {
				return msg, nil
			}
			if isPeerCacheError(mErr) && !peerRefreshed {
				peerRefreshed = true
				plugins.RefreshPeerCache(m)
				msg, mErr = m.ReplyMedia(cached, opts)
				if mErr == nil && msg != nil {
					return msg, nil
				}
			}
			if !isPeerCacheError(mErr) {
				p.clearCachedStartPicMedia(startPic)
			}
		}

		msg, mErr := m.ReplyMedia(startPic, opts)
		if mErr != nil && isPeerCacheError(mErr) && !peerRefreshed {
			peerRefreshed = true
			plugins.RefreshPeerCache(m)
			msg, mErr = m.ReplyMedia(startPic, opts)
		}
		if mErr == nil && msg != nil {
			p.storeCachedStartPicMedia(startPic, msg)
		}
		return msg, mErr
	}

	if startPic != "" {
		sentMsg, err = tryMedia(replyMarkup)
		if err != nil && (strings.Contains(err.Error(), "BUTTON_URL_INVALID") || strings.Contains(err.Error(), "BUTTON_DATA_INVALID")) {
			sentMsg, err = tryMedia(nil)
		}
	}

	if err != nil || sentMsg == nil {
		sentMsg, err = m.Reply(welcomeText, &telegram.SendOptions{
			ParseMode:   "html",
			ReplyMarkup: replyMarkup,
		})
		if err != nil && isPeerCacheError(err) && !peerRefreshed {
			peerRefreshed = true
			plugins.RefreshPeerCache(m)
			sentMsg, err = m.Reply(welcomeText, &telegram.SendOptions{
				ParseMode:   "html",
				ReplyMarkup: replyMarkup,
			})
		}
	}

	if (err != nil || sentMsg == nil) && m.Client != nil {
		var targetPeer any
		if m.Peer != nil {
			targetPeer = m.Peer
		} else if privateUserID != 0 {
			targetPeer = privateUserID
		} else if m.ChatID() != 0 {
			targetPeer = m.ChatID()
		}
		if targetPeer != nil {
			sentMsg, err = m.Client.SendMessage(targetPeer, welcomeText, &telegram.SendOptions{
				ParseMode:   "html",
				ReplyMarkup: replyMarkup,
			})
			if err != nil && (strings.Contains(err.Error(), "BUTTON_URL_INVALID") || strings.Contains(err.Error(), "BUTTON_DATA_INVALID")) {
				sentMsg, err = m.Client.SendMessage(targetPeer, welcomeText, &telegram.SendOptions{
					ParseMode: "html",
				})
			}
		}
	}

	return sentMsg, err
}

// FormatBatchStartedText constructs the initial temporary status message text.
func FormatBatchStartedText(batchName string, totalItems int) string {
	return batch.FormatDeliveryStartedText(batchName, totalItems)
}

// FormatBatchCompleteText constructs the final completion message text.
func FormatBatchCompleteText(batchName string, deliveredCount, totalItems int) string {
	return batch.FormatDeliveryCompleteText(batchName, deliveredCount, totalItems)
}

func (p *Plugin) deliverBatch(m *telegram.NewMessage, user *telegram.UserObj, batchID string) error {
	if p.appCtx == nil || p.appCtx.Batch == nil {
		_, err := m.Reply("⚠️ <b>Batch service is unavailable.</b>", &telegram.SendOptions{ParseMode: "html"})
		return err
	}

	var userID int64
	if user != nil && user.ID != 0 {
		userID = user.ID
	} else {
		userID = m.SenderID()
		if userID == 0 {
			userID = m.ChatID()
		}
	}

	if p.isMaintenanceMode() {
		isAdmin := p.appCtx.Config != nil && p.appCtx.Config.IsAdmin(userID)
		if !isAdmin {
			_, err := m.Reply("⚠️ <b>Bot is currently under maintenance. Batch delivery is temporarily paused.</b>", &telegram.SendOptions{ParseMode: "html"})
			return err
		}
	}

	// Force Subscribe Verification Flow
	payload := "batch_" + batchID
	if p.appCtx.FSub != nil {
		isAdmin := false
		if p.appCtx.Config != nil {
			isAdmin = p.appCtx.Config.IsAdmin(userID) || p.appCtx.Config.IsOwner(userID)
		}

		if !isAdmin {
			markup, unjoined := p.appCtx.FSub.BuildDynamicFSubKeyboard(context.Background(), p.appCtx.Client, userID, payload)
			if len(unjoined) > 0 && markup != nil {
				promptMsg, err := m.Reply("<b>Pʟᴇᴀꜱᴇ Jᴏɪɴ Oᴜʀ Cʜᴀɴɴᴇʟs Tᴏ Aᴄᴄᴇss Tʜɪs Bᴀᴛᴄʜ Cᴏʟʟᴇᴄᴛɪᴏɴ 🚀</b>", &telegram.SendOptions{
					ParseMode:   "html",
					ReplyMarkup: markup,
				})
				if err != nil {
					return err
				}

				var promptMsgID int32
				if promptMsg != nil {
					promptMsgID = promptMsg.ID
				}

				checkSuccess := p.appCtx.FSub.CheckLoopSubDynamic(context.Background(), p.appCtx.Client, userID, m.ChatID(), promptMsgID, payload, unjoined...)
				if checkSuccess {
					if p.appCtx.Client != nil && promptMsgID != 0 {
						_, _ = p.appCtx.Client.DeleteMessages(m.ChatID(), []int32{promptMsgID})
					}
				} else {
					return nil
				}
			}
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	meta, err := p.appCtx.Batch.GetBatch(ctx, batchID)
	if err != nil || meta == nil || meta.Status != "finalized" {
		_, err := m.Reply("⚠️ <b>Batch not found or has been removed.</b>", &telegram.SendOptions{ParseMode: "html"})
		return err
	}

	items, err := p.appCtx.Batch.GetBatchItems(ctx, batchID)
	if err != nil || len(items) == 0 {
		_, err := m.Reply("⚠️ <b>This batch contains no items.</b>", &telegram.SendOptions{ParseMode: "html"})
		return err
	}

	chatID := m.ChatID()

	// Step 1: Send initial temporary status message
	statusText := FormatBatchStartedText(meta.BatchName, len(items))
	var statusMsg *telegram.NewMessage
	var statusErr error
	if p.appCtx != nil && p.appCtx.Client != nil {
		statusMsg, statusErr = p.appCtx.Client.SendMessage(chatID, statusText, &telegram.SendOptions{ParseMode: "html"})
	}
	if statusErr != nil || statusMsg == nil {
		statusMsg, _ = m.Reply(statusText, &telegram.SendOptions{ParseMode: "html"})
	}

	deliveredCount := 0

	// Step 2: Deliver all files in original stored order
	for _, item := range items {
		if item == nil {
			continue
		}

		select {
		case <-ctx.Done():
			break
		default:
		}

		if item.ItemType == "text" {
			textToSend := item.TextContent
			if textToSend == "" {
				textToSend = item.Caption
			}
			sent, sendErr := m.Respond(textToSend, &telegram.SendOptions{ParseMode: "html"})
			if sendErr != nil {
				sent, sendErr = m.Respond(textToSend, &telegram.SendOptions{})
			}
			if sendErr == nil {
				deliveredCount++
				if sent != nil && p.appCtx != nil && p.appCtx.AutoDelete != nil {
					_ = p.appCtx.AutoDelete.ScheduleFileDelete(chatID, sent.ID)
				}
			}
			time.Sleep(150 * time.Millisecond)
			continue
		}

		var mediaToSend any = item.TelegramFileID
		if resolvedMedia, err := delivery.ResolveInputMedia(item.TelegramFileID, item.StorageReference); err == nil && resolvedMedia != nil {
			mediaToSend = resolvedMedia
		} else if resolved, err := telegram.ResolveBotFileID(item.TelegramFileID); err == nil && resolved != nil {
			mediaToSend = resolved
		}

		mediaOpts := &telegram.MediaOptions{
			Caption:       item.Caption,
			ParseMode:     "html",
			ForceDocument: item.ItemType == "document",
		}

		var sentMedia *telegram.NewMessage
		var sendErr error
		for attempt := 0; attempt < 3; attempt++ {
			if p.appCtx.Client != nil {
				sentMedia, sendErr = p.appCtx.Client.SendMedia(chatID, mediaToSend, mediaOpts)
			} else {
				sentMedia, sendErr = m.RespondMedia(mediaToSend, mediaOpts)
			}
			if sendErr == nil {
				break
			}
			if strings.Contains(sendErr.Error(), "FLOOD_WAIT_") {
				time.Sleep(3 * time.Second)
				continue
			}
			break
		}

		if sendErr == nil {
			deliveredCount++
			if sentMedia != nil && p.appCtx != nil && p.appCtx.AutoDelete != nil {
				_ = p.appCtx.AutoDelete.ScheduleFileDelete(chatID, sentMedia.ID)
			}
		}
		time.Sleep(250 * time.Millisecond)
	}

	// Step 3: Remove only the initial temporary status message sent in Step 1
	if statusMsg != nil {
		if p.appCtx != nil && p.appCtx.Client != nil {
			_, _ = p.appCtx.Client.DeleteMessages(chatID, []int32{statusMsg.ID})
		} else {
			_, _ = statusMsg.Delete()
		}
	}

	// Step 4: Send a completely NEW completion message below all delivered files
	completionText := FormatBatchCompleteText(meta.BatchName, deliveredCount, len(items))
	var completionMsg *telegram.NewMessage
	var compErr error
	if p.appCtx != nil && p.appCtx.Client != nil {
		completionMsg, compErr = p.appCtx.Client.SendMessage(chatID, completionText, &telegram.SendOptions{ParseMode: "html"})
	}
	if compErr != nil || completionMsg == nil {
		completionMsg, _ = m.Respond(completionText, &telegram.SendOptions{ParseMode: "html"})
	}
	if completionMsg != nil && p.appCtx != nil && p.appCtx.AutoDelete != nil {
		_ = p.appCtx.AutoDelete.TrackSentMessage(chatID, completionMsg.ID, "batch_complete")
	}

	return nil
}
