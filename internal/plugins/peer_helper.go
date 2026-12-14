package plugins

import (
	"strconv"
	"strings"
	"time"

	"github.com/amarnathcjd/gogram/telegram"
)

func isPeerCached(client *telegram.Client, rawID, normID int64) bool {
	if client == nil {
		return false
	}
	if normID != 0 && client.IdInCache(normID) {
		return true
	}
	if rawID != 0 && rawID != normID && client.IdInCache(rawID) {
		return true
	}
	return false
}

// RefreshPeerCache actively refreshes Gogram's peer cache for the message's sender and chat.
// It resolves the sender username directly when available and falls back to GetDifference.
func RefreshPeerCache(m *telegram.NewMessage) bool {
	if m == nil || m.Client == nil {
		return false
	}

	client := m.Client
	targetID := m.SenderID()
	if targetID == 0 && m.IsPrivate() {
		targetID = m.ChatID()
	}
	if targetID == 0 && m.Sender != nil && m.Sender.ID != 0 {
		targetID = m.Sender.ID
	}
	normID := NormalizePeerID(targetID)

	if m.Sender != nil && m.Sender.Username != "" {
		_, _ = client.ResolveUsername(m.Sender.Username)
		if isPeerCached(client, targetID, normID) {
			HydrateMessage(m, targetID)
			return true
		}
	}

	pts := client.ExportPts()
	if pts > 0 {
		_, _ = client.GetDifference(pts, 100)
	} else if state, err := client.UpdatesGetState(); err == nil && state != nil && state.Pts > 0 {
		// Fetch slightly before current Pts so the active update's user/peer is included in the diff.
		diffPts := state.Pts - 25
		if diffPts < 1 {
			diffPts = 1
		}
		_, _ = client.GetDifference(diffPts, 100)
	}

	if targetID != 0 {
		HydrateMessage(m, targetID)
	}
	return isPeerCached(client, targetID, normID)
}

// EnsurePeerCached ensures that the message's sender and chat peers are fully resolved and present in Gogram's cache.
// This eliminates the race condition where Gogram processes new incoming messages in parallel with its
// asynchronous peer-fetching (fetchPeersBeforeUpdate), which otherwise causes the first message or command
// from a user to be silently dropped or rejected with "missing from cache".
func EnsurePeerCached(m *telegram.NewMessage, timeout time.Duration) bool {
	if m == nil || m.Client == nil {
		return false
	}

	targetID := m.SenderID()
	if targetID == 0 && m.IsPrivate() {
		targetID = m.ChatID()
	}
	if targetID == 0 && m.Sender != nil && m.Sender.ID != 0 {
		targetID = m.Sender.ID
	}
	if targetID == 0 {
		return false
	}

	client := m.Client
	normID := NormalizePeerID(targetID)

	// Fast path: already present in cache.
	if isPeerCached(client, targetID, normID) {
		HydrateMessage(m, targetID)
		return true
	}

	// Poll briefly for Gogram's background fetchPeersBeforeUpdate to finish before forcing GetDifference.
	pollWindow := timeout
	if pollWindow > 1000*time.Millisecond {
		pollWindow = 1000 * time.Millisecond
	}
	deadline := time.Now().Add(pollWindow)
	for time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		if isPeerCached(client, targetID, normID) {
			HydrateMessage(m, targetID)
			return true
		}
	}

	// Active refresh: resolve username directly if available, then fall back to GetDifference.
	if RefreshPeerCache(m) {
		return true
	}

	// Allow any final brief propagation up to the remaining budget.
	remaining := timeout - pollWindow
	if remaining > 400*time.Millisecond {
		remaining = 400 * time.Millisecond
	}
	if remaining > 0 {
		finalDeadline := time.Now().Add(remaining)
		for time.Now().Before(finalDeadline) {
			time.Sleep(25 * time.Millisecond)
			if isPeerCached(client, targetID, normID) {
				HydrateMessage(m, targetID)
				return true
			}
		}
	}

	HydrateMessage(m, targetID)
	return isPeerCached(client, targetID, normID)
}

// NormalizePeerID converts a negative channel ID (-100...) into a positive raw channel ID
// matching how Gogram's InputChannels cache map indexes channel peers.
func NormalizePeerID(id int64) int64 {
	if id < 0 {
		s := strconv.FormatInt(id, 10)
		if strings.HasPrefix(s, "-100") {
			if parsed, err := strconv.ParseInt(strings.TrimPrefix(s, "-100"), 10, 64); err == nil {
				return parsed
			}
		}
		return -id
	}
	return id
}

// HydrateMessage ensures that m.Sender, m.Peer, and m.Chat are populated with full user details
// once the user has been placed in Gogram's cache.
func HydrateMessage(m *telegram.NewMessage, targetID int64) {
	if m == nil || m.Client == nil || targetID == 0 {
		return
	}

	client := m.Client

	// Hydrate Sender if missing or empty (Gogram creates empty &UserObj{} when user was not yet in cache)
	if m.Sender == nil || m.Sender.ID == 0 {
		if user, err := client.GetUser(targetID); err == nil && user != nil && user.ID != 0 {
			m.Sender = user
		}
	}

	// Hydrate Peer if missing
	if m.Peer == nil && m.IsPrivate() {
		if peerUser, err := client.GetPeerUser(targetID); err == nil && peerUser != nil {
			m.Peer = peerUser
		} else if m.Sender != nil && m.Sender.ID != 0 {
			m.Peer = &telegram.InputPeerUser{
				UserID:     m.Sender.ID,
				AccessHash: m.Sender.AccessHash,
			}
		}
	}

	// Hydrate Chat if missing or ID == 0
	if m.IsPrivate() {
		if (m.Chat == nil || m.Chat.ID == 0) && m.Sender != nil && m.Sender.ID != 0 {
			m.Chat = &telegram.ChatObj{
				ID:    m.Sender.ID,
				Title: m.Sender.FirstName,
			}
		}
	}
}
