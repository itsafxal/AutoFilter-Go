package delivery

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/amarnathcjd/gogram/telegram"
	"github.com/itsafxal/AutoFilter-Go/internal/cache"
)

const shortFileTokenPrefix = "tok_"

var (
	// shortFileTokenCache maps short deterministic callback/deep-link tokens ("tok_<12hex>") back to long FileIDs.
	shortFileTokenCache = cache.New[string, string](10000, 24*time.Hour)
)

// RegisterShortFileToken returns fileID directly if it fits inside Telegram's 59-byte payload margin
// ("file#" + id <= 64 bytes), or maps it to a short deterministic token ("tok_<12hex>") in a bounded LRU cache.
func RegisterShortFileToken(fileID string) string {
	if len("file#"+fileID) <= 64 || fileID == "" {
		return fileID
	}
	sum := sha256.Sum256([]byte(fileID))
	token := shortFileTokenPrefix + hex.EncodeToString(sum[:6])
	shortFileTokenCache.Set(token, fileID)
	return token
}

// ResolveShortFileToken unwraps a "tok_<12hex>" callback/deep-link token back to its full FileID if present.
func ResolveShortFileToken(id string) string {
	if !strings.HasPrefix(id, shortFileTokenPrefix) {
		return id
	}
	if full, ok := shortFileTokenCache.Get(id); ok && full != "" {
		return full
	}
	return id
}

var (
	// fileRefCache stores fresh Telegram FileReference bytes keyed by file_id with bounded LRU+TTL eviction.
	fileRefCache = cache.New[string, []byte](10000, 6*time.Hour)
)

// StoreFreshFileRef caches a fresh Telegram file reference byte slice for a file_id.
func StoreFreshFileRef(fileID string, ref []byte) {
	if fileID != "" && len(ref) > 0 {
		copied := append([]byte(nil), ref...)
		fileRefCache.Set(fileID, copied)
	}
}

// GetFreshFileRef retrieves a cached fresh Telegram file reference byte slice for a file_id.
func GetFreshFileRef(fileID string) ([]byte, bool) {
	if fileID == "" {
		return nil, false
	}
	if ref, ok := fileRefCache.Get(fileID); ok && len(ref) > 0 {
		return ref, true
	}
	return nil, false
}

// DeliveredMessage records the chat and message ID where a file was delivered.
type DeliveredMessage struct {
	ChatID int64
	MsgID  int32
}

var (
	// deliveredMsgCache stores the last known delivered message for a file_id with bounded LRU+TTL eviction.
	deliveredMsgCache = cache.New[string, *DeliveredMessage](10000, 6*time.Hour)
)

// StoreDeliveredMessage tracks where a file was sent so fresh references can be retrieved directly from Telegram.
func StoreDeliveredMessage(fileID string, chatID int64, msgID int32) {
	if fileID != "" && chatID != 0 && msgID != 0 {
		deliveredMsgCache.Set(fileID, &DeliveredMessage{ChatID: chatID, MsgID: msgID})
	}
}

// GetDeliveredMessage retrieves the last known delivery location for a file.
func GetDeliveredMessage(fileID string) (*DeliveredMessage, bool) {
	if fileID == "" {
		return nil, false
	}
	if dm, ok := deliveredMsgCache.Get(fileID); ok && dm != nil {
		return dm, true
	}
	return nil, false
}

// ExtractFileRefFromMessage extracts the cryptographic file reference from a Telegram NewMessage.
func ExtractFileRefFromMessage(msg *telegram.NewMessage) []byte {
	if msg == nil || msg.Message == nil || msg.Message.Media == nil {
		return nil
	}
	switch m := msg.Message.Media.(type) {
	case *telegram.MessageMediaDocument:
		if doc, ok := m.Document.(*telegram.DocumentObj); ok && len(doc.FileReference) > 0 {
			return doc.FileReference
		}
	case *telegram.MessageMediaPhoto:
		if photo, ok := m.Photo.(*telegram.PhotoObj); ok && len(photo.FileReference) > 0 {
			return photo.FileReference
		}
	}
	return nil
}

const (
	webLocationFlag   = 1 << 24
	fileReferenceFlag = 1 << 25
)

// ParsedFileID represents the unpacked parameters of a Telegram Bot API file_id.
type ParsedFileID struct {
	Major         int
	Minor         int
	FileType      int32
	DCID          int32
	MediaID       int64
	AccessHash    int64
	FileReference []byte
}

// rleDecode performs zero-byte Run-Length Decoding on serialized Telegram file_id bytes.
func rleDecode(s []byte) []byte {
	var r []byte
	z := false
	for _, b := range s {
		if b == 0 {
			z = true
			continue
		}
		if z {
			r = append(r, make([]byte, b)...)
			z = false
		} else {
			r = append(r, b)
		}
	}
	return r
}

// decodeBase64FileID decodes a file_id string trying URL-safe and standard base64 formats with padding.
func decodeBase64FileID(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, errors.New("empty string")
	}
	padLen := (4 - (len(s) % 4)) % 4
	padded := s + strings.Repeat("=", padLen)

	if b, err := base64.URLEncoding.DecodeString(padded); err == nil {
		return b, nil
	}
	if b, err := base64.RawURLEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	if b, err := base64.StdEncoding.DecodeString(padded); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(s)
}

// readTLBytes reads Telegram TL-serialized bytes (length prefix + padding to 4 bytes).
func readTLBytes(buf *bytes.Reader) ([]byte, error) {
	first, err := buf.ReadByte()
	if err != nil {
		return nil, err
	}

	var length int
	if first <= 253 {
		length = int(first)
		pad := (4 - ((length + 1) % 4)) % 4
		data := make([]byte, length)
		if _, err := buf.Read(data); err != nil {
			return nil, err
		}
		if pad > 0 {
			discard := make([]byte, pad)
			_, _ = buf.Read(discard)
		}
		return data, nil
	}

	// 254 indicates 3 bytes length in little-endian
	lenBytes := make([]byte, 3)
	if _, err := buf.Read(lenBytes); err != nil {
		return nil, err
	}
	length = int(lenBytes[0]) | (int(lenBytes[1]) << 8) | (int(lenBytes[2]) << 16)
	pad := (4 - (length % 4)) % 4
	data := make([]byte, length)
	if _, err := buf.Read(data); err != nil {
		return nil, err
	}
	if pad > 0 {
		discard := make([]byte, pad)
		_, _ = buf.Read(discard)
	}
	return data, nil
}

// UnpackFileID unpacks a Telegram Bot API file_id string into MTProto routing components.
func UnpackFileID(fileID string) (*ParsedFileID, error) {
	// 1. Try Gogram's UnpackBotFileID first (handles 28-byte and 20-byte modern Bot API packed IDs)
	if fID, accessHash, fileType, dcID, _ := telegram.UnpackBotFileID(fileID); fID != 0 && accessHash != 0 && dcID >= 1 && dcID <= 5 {
		return &ParsedFileID{
			FileType:      fileType,
			DCID:          dcID,
			MediaID:       fID,
			AccessHash:    accessHash,
			FileReference: nil,
		}, nil
	}

	// 2. Decode base64
	raw, err := decodeBase64FileID(fileID)
	if err != nil {
		return nil, err
	}

	// Telegram Bot API file IDs use zero-byte RLE encoding
	decoded := rleDecode(raw)
	if len(decoded) < 10 {
		decoded = raw
	}
	if len(decoded) < 10 {
		return nil, errors.New("file_id payload too short")
	}

	// Read version from end
	major := int(decoded[len(decoded)-1])
	var minor int
	body := decoded[:len(decoded)-1]
	if major >= 4 && len(decoded) >= 2 {
		minor = int(decoded[len(decoded)-2])
		body = decoded[:len(decoded)-2]
	}

	buf := bytes.NewReader(body)
	if buf.Len() < 8 {
		return nil, errors.New("insufficient header bytes in file_id")
	}

	var rawFileType, dcID int32
	if err := binary.Read(buf, binary.LittleEndian, &rawFileType); err != nil {
		return nil, err
	}
	if err := binary.Read(buf, binary.LittleEndian, &dcID); err != nil {
		return nil, err
	}

	hasWebLocation := (rawFileType & webLocationFlag) != 0
	hasFileRef := (rawFileType & fileReferenceFlag) != 0
	cleanFileType := rawFileType &^ (webLocationFlag | fileReferenceFlag)

	if hasWebLocation {
		return nil, errors.New("web location file_ids are not supported for MTProto document delivery")
	}

	var fileRef []byte
	if hasFileRef {
		ref, err := readTLBytes(buf)
		if err == nil {
			fileRef = ref
		}
	}

	if buf.Len() < 16 {
		return nil, errors.New("insufficient bytes for media_id and access_hash in file_id")
	}

	var mediaID, accessHash int64
	if err := binary.Read(buf, binary.LittleEndian, &mediaID); err != nil {
		return nil, err
	}
	if err := binary.Read(buf, binary.LittleEndian, &accessHash); err != nil {
		return nil, err
	}

	// Validate DCID and non-zero identifiers: Telegram only operates DCs 1 through 5
	if dcID < 1 || dcID > 5 || mediaID == 0 || accessHash == 0 {
		// Fallback to Gogram's ResolveBotFileID parser
		if res, gErr := telegram.ResolveBotFileID(fileID); gErr == nil && res != nil {
			switch m := res.(type) {
			case *telegram.MessageMediaDocument:
				if doc, ok := m.Document.(*telegram.DocumentObj); ok && doc.DcID >= 1 && doc.DcID <= 5 {
					return &ParsedFileID{
						FileType:      cleanFileType,
						DCID:          doc.DcID,
						MediaID:       doc.ID,
						AccessHash:    doc.AccessHash,
						FileReference: fileRef,
					}, nil
				}
			case *telegram.MessageMediaPhoto:
				if photo, ok := m.Photo.(*telegram.PhotoObj); ok && photo.DcID >= 1 && photo.DcID <= 5 {
					return &ParsedFileID{
						FileType:      2,
						DCID:          photo.DcID,
						MediaID:       photo.ID,
						AccessHash:    photo.AccessHash,
						FileReference: fileRef,
					}, nil
				}
			}
		}
		return nil, fmt.Errorf("invalid file_id components: dcID=%d, mediaID=%d", dcID, mediaID)
	}

	return &ParsedFileID{
		Major:         major,
		Minor:         minor,
		FileType:      cleanFileType,
		DCID:          dcID,
		MediaID:       mediaID,
		AccessHash:    accessHash,
		FileReference: fileRef,
	}, nil
}

// ResolveInputMedia converts a file_id and optional file_ref from the database into a native MTProto InputMedia.
func ResolveInputMedia(fileID string, fileRefStr string) (telegram.InputMedia, error) {
	parsed, err := UnpackFileID(fileID)
	if err != nil {
		// Try Gogram's built-in parser as fallback
		if res, errGogram := telegram.ResolveBotFileID(fileID); errGogram == nil && res != nil {
			switch m := res.(type) {
			case *telegram.MessageMediaDocument:
				if doc, ok := m.Document.(*telegram.DocumentObj); ok {
					return &telegram.InputMediaDocument{
						ID: &telegram.InputDocumentObj{
							ID:            doc.ID,
							AccessHash:    doc.AccessHash,
							FileReference: doc.FileReference,
						},
					}, nil
				}
			case *telegram.MessageMediaPhoto:
				if photo, ok := m.Photo.(*telegram.PhotoObj); ok {
					return &telegram.InputMediaPhoto{
						ID: &telegram.InputPhotoObj{
							ID:            photo.ID,
							AccessHash:    photo.AccessHash,
							FileReference: photo.FileReference,
						},
					}, nil
				}
			}
		}
		return nil, err
	}

	// Determine file reference, prioritizing fresh in-memory cache and updated DB reference over static file_id
	var fileRef []byte
	if cachedRef, ok := GetFreshFileRef(fileID); ok && len(cachedRef) > 0 {
		fileRef = cachedRef
	} else if strings.TrimSpace(fileRefStr) != "" {
		if refBytes, err := decodeBase64FileID(fileRefStr); err == nil && len(refBytes) > 0 {
			fileRef = refBytes
		}
	}
	if len(fileRef) == 0 {
		fileRef = parsed.FileReference
	}

	// Photo type (FileType 2)
	if parsed.FileType == 2 {
		return &telegram.InputMediaPhoto{
			ID: &telegram.InputPhotoObj{
				ID:            parsed.MediaID,
				AccessHash:    parsed.AccessHash,
				FileReference: fileRef,
			},
		}, nil
	}

	// All other types (document, video, audio, voice, sticker, animation) map to InputMediaDocument
	return &telegram.InputMediaDocument{
		ID: &telegram.InputDocumentObj{
			ID:            parsed.MediaID,
			AccessHash:    parsed.AccessHash,
			FileReference: fileRef,
		},
	}, nil
}

// ResolveDownloadMedia converts a file_id, file_ref, and metadata into a native MTProto media object
// (*telegram.DocumentObj or *telegram.PhotoObj) that is natively supported by Gogram's GetFileLocation
// and DownloadChunk for streaming and direct HTTP downloads.
func ResolveDownloadMedia(fileID string, fileRefStr string, fileName string, fileSize int64, mimeType string) (any, error) {
	// Determine file reference, prioritizing fresh in-memory cache and updated DB reference
	var fileRef []byte
	if cachedRef, ok := GetFreshFileRef(fileID); ok && len(cachedRef) > 0 {
		fileRef = cachedRef
	} else if strings.TrimSpace(fileRefStr) != "" {
		if refBytes, err := decodeBase64FileID(fileRefStr); err == nil && len(refBytes) > 0 {
			fileRef = refBytes
		}
	}

	parsed, err := UnpackFileID(fileID)
	if err != nil {
		// Try Gogram's built-in parser as fallback
		if res, errGogram := telegram.ResolveBotFileID(fileID); errGogram == nil && res != nil {
			switch m := res.(type) {
			case *telegram.MessageMediaDocument:
				if doc, ok := m.Document.(*telegram.DocumentObj); ok {
					if len(fileRef) > 0 {
						doc.FileReference = fileRef
					}
					if fileSize > 0 {
						doc.Size = fileSize
					}
					if mimeType != "" {
						doc.MimeType = mimeType
					}
					if fileName != "" {
						doc.Attributes = append(doc.Attributes, &telegram.DocumentAttributeFilename{
							FileName: fileName,
						})
					}
					return doc, nil
				}
			case *telegram.MessageMediaPhoto:
				if photo, ok := m.Photo.(*telegram.PhotoObj); ok {
					if len(fileRef) > 0 {
						photo.FileReference = fileRef
					}
					return photo, nil
				}
			}
			return res, nil
		}
		return nil, err
	}

	if len(fileRef) == 0 {
		fileRef = parsed.FileReference
	}

	// Photo type (FileType 2)
	if parsed.FileType == 2 {
		return &telegram.PhotoObj{
			ID:            parsed.MediaID,
			AccessHash:    parsed.AccessHash,
			FileReference: fileRef,
			DcID:          parsed.DCID,
			Sizes: []telegram.PhotoSize{
				&telegram.PhotoSizeObj{
					Type: "x",
					Size: int32(fileSize),
				},
			},
		}, nil
	}

	// All other types (document, video, audio, etc.) map to DocumentObj
	var attrs []telegram.DocumentAttribute
	if fileName != "" {
		attrs = append(attrs, &telegram.DocumentAttributeFilename{
			FileName: fileName,
		})
	}

	return &telegram.DocumentObj{
		ID:            parsed.MediaID,
		AccessHash:    parsed.AccessHash,
		FileReference: fileRef,
		DcID:          parsed.DCID,
		Size:          fileSize,
		MimeType:      mimeType,
		Attributes:    attrs,
	}, nil
}
