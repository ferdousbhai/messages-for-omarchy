package wa

import (
	"strings"

	waProto "go.mau.fi/whatsmeow/binary/proto"
)

// mediaFile is what every message with a file says of it.
type mediaFile interface {
	GetDirectPath() string
	GetMediaKey() []byte
	GetFileSHA256() []byte
	GetFileEncSHA256() []byte
	GetFileLength() uint64
}

func mediaOf(kind, caption string, f mediaFile) *Media {
	return &Media{
		Type:          kind,
		Caption:       caption,
		DirectPath:    f.GetDirectPath(),
		MediaKey:      clone(f.GetMediaKey()),
		FileSHA256:    clone(f.GetFileSHA256()),
		FileEncSHA256: clone(f.GetFileEncSHA256()),
		FileLength:    f.GetFileLength(),
	}
}

func extractMedia(m *waProto.Message, pm *ParsedMessage) {
	img := m.GetImageMessage()
	if img == nil {
		img = m.GetInstantImageMessage()
	}
	if img != nil {
		if pm.Text == "" {
			pm.Text = img.GetCaption()
		}
		pm.Media = mediaOf("image", img.GetCaption(), img)
	}

	vid := m.GetVideoMessage()
	if vid == nil {
		vid = m.GetPtvMessage() // a video note (round video)
	}
	if vid != nil {
		if pm.Text == "" {
			pm.Text = vid.GetCaption()
		}
		mediaType := "video"
		if vid.GetGifPlayback() {
			mediaType = "gif"
		}
		pm.Media = mediaOf(mediaType, vid.GetCaption(), vid)
	}

	if aud := m.GetAudioMessage(); aud != nil {
		pm.Media = mediaOf("audio", pm.Text, aud)
	}

	if doc := m.GetDocumentMessage(); doc != nil {
		if pm.Text == "" {
			pm.Text = doc.GetCaption()
		}
		pm.Media = mediaOf("document", doc.GetCaption(), doc)
		pm.Media.Filename, pm.Media.PageCount = doc.GetFileName(), doc.GetPageCount()
	}

	if sticker := m.GetStickerMessage(); sticker != nil {
		pm.Media = mediaOf("sticker", "", sticker)
	}
}

func extractLocation(m *waProto.Message, pm *ParsedMessage) {
	if loc := m.GetLocationMessage(); loc != nil {
		pm.Location = &Location{
			Latitude:  loc.GetDegreesLatitude(),
			Longitude: loc.GetDegreesLongitude(),
		}
		pm.Media = &Media{Type: "location", Caption: strings.TrimSpace(loc.GetName())}
		return
	}
	if live := m.GetLiveLocationMessage(); live != nil {
		pm.Location = &Location{
			Latitude:  live.GetDegreesLatitude(),
			Longitude: live.GetDegreesLongitude(),
		}
		pm.Media = &Media{Type: "live_location", Caption: strings.TrimSpace(live.GetCaption())}
	}
}
