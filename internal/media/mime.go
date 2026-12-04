package media

import (
	"path/filepath"
	"slices"
	"strings"
)

// Kind is the coarse media category; it decides upnp:class and DLNA flags.
type Kind int

const (
	KindVideo Kind = iota + 1
	KindAudio
	KindImage
	KindSubtitle
)

// Type describes how a file extension is announced to clients.
type Type struct {
	Mime string
	Kind Kind
}

var byExt = map[string]Type{
	// video
	".mkv":  {"video/x-matroska", KindVideo},
	".mp4":  {"video/mp4", KindVideo},
	".m4v":  {"video/mp4", KindVideo},
	".mov":  {"video/quicktime", KindVideo},
	".avi":  {"video/x-msvideo", KindVideo},
	".wmv":  {"video/x-ms-wmv", KindVideo},
	".asf":  {"video/x-ms-asf", KindVideo},
	".flv":  {"video/x-flv", KindVideo},
	".webm": {"video/webm", KindVideo},
	".mpg":  {"video/mpeg", KindVideo},
	".mpeg": {"video/mpeg", KindVideo},
	".vob":  {"video/mpeg", KindVideo},
	".ts":   {"video/vnd.dlna.mpeg-tts", KindVideo},
	".m2ts": {"video/vnd.dlna.mpeg-tts", KindVideo},
	".mts":  {"video/vnd.dlna.mpeg-tts", KindVideo},
	".3gp":  {"video/3gpp", KindVideo},
	".rmvb": {"application/vnd.rn-realmedia-vbr", KindVideo},
	".rm":   {"application/vnd.rn-realmedia", KindVideo},
	// audio
	".mp3":  {"audio/mpeg", KindAudio},
	".flac": {"audio/flac", KindAudio},
	".m4a":  {"audio/mp4", KindAudio},
	".aac":  {"audio/aac", KindAudio},
	".wav":  {"audio/wav", KindAudio},
	".ogg":  {"audio/ogg", KindAudio},
	".opus": {"audio/ogg", KindAudio},
	".wma":  {"audio/x-ms-wma", KindAudio},
	".ape":  {"audio/x-ape", KindAudio},
	".dsf":  {"audio/x-dsf", KindAudio},
	// image
	".jpg":  {"image/jpeg", KindImage},
	".jpeg": {"image/jpeg", KindImage},
	".png":  {"image/png", KindImage},
	".gif":  {"image/gif", KindImage},
	".bmp":  {"image/bmp", KindImage},
	".webp": {"image/webp", KindImage},
	// subtitles are not listed as items; they ride along with a video
	".srt": {"text/srt", KindSubtitle},
}

// Lookup returns the media type for a file name, by extension.
func Lookup(name string) (Type, bool) {
	t, ok := byExt[strings.ToLower(filepath.Ext(name))]
	return t, ok
}

// UPnPClass returns the upnp:class for an item of this kind.
func (k Kind) UPnPClass() string {
	switch k {
	case KindVideo:
		return "object.item.videoItem"
	case KindAudio:
		return "object.item.audioItem.musicTrack"
	case KindImage:
		return "object.item.imageItem.photo"
	default:
		return "object.item"
	}
}

// DLNA.ORG_FLAGS: DLNA v1.5 + connection stall + background transfer, plus
// streaming (A/V) or interactive (images) transfer mode.
const (
	flagsStreaming   = "01700000000000000000000000000000"
	flagsInteractive = "00F00000000000000000000000000000"
)

// ContentFeatures is the 4th protocolInfo field and the value of the
// contentFeatures.dlna.org header. OP=01: byte-range seek supported; CI=0: not
// transcoded. No DLNA.ORG_PN: a wrong profile name is worse than none.
func (t Type) ContentFeatures() string {
	if t.Kind == KindSubtitle {
		return "*"
	}
	flags := flagsStreaming
	if t.Kind == KindImage {
		flags = flagsInteractive
	}
	return "DLNA.ORG_OP=01;DLNA.ORG_CI=0;DLNA.ORG_FLAGS=" + flags
}

// TransferMode is the default transferMode.dlna.org value.
func (t Type) TransferMode() string {
	if t.Kind == KindVideo || t.Kind == KindAudio {
		return "Streaming"
	}
	return "Interactive"
}

// ProtocolInfo is the res@protocolInfo attribute.
func (t Type) ProtocolInfo() string {
	return "http-get:*:" + t.Mime + ":" + t.ContentFeatures()
}

// SourceProtocolInfo lists every format we can serve, for
// ConnectionManager#GetProtocolInfo.
func SourceProtocolInfo() string {
	var mimes []string
	for _, t := range byExt {
		if t.Kind != KindSubtitle && !slices.Contains(mimes, t.Mime) {
			mimes = append(mimes, t.Mime)
		}
	}
	slices.Sort(mimes)
	parts := make([]string, len(mimes))
	for i, m := range mimes {
		parts[i] = "http-get:*:" + m + ":*"
	}
	return strings.Join(parts, ",")
}
