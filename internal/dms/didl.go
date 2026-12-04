package dms

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/whyun-studio/goodlna/internal/media"
	"github.com/whyun-studio/goodlna/internal/upnp"
)

const didlHeader = `<DIDL-Lite xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/"` +
	` xmlns:dc="http://purl.org/dc/elements/1.1/"` +
	` xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/"` +
	` xmlns:dlna="urn:schemas-dlna-org:metadata-1-0/"` +
	` xmlns:sec="http://www.sec.co.kr/">`

// mediaURL is where a file is streamed from. The real extension is kept in the
// URL because some renderers sniff the format from it.
func mediaURL(base, id, path string) string {
	return base + "/media/" + id + strings.ToLower(filepath.Ext(path))
}

// buildDIDL renders objects as a DIDL-Lite document. base is
// "http://<host the client used>:<port>".
func buildDIDL(objs []media.Object, base string) string {
	var b strings.Builder
	b.WriteString(didlHeader)
	for _, o := range objs {
		if o.IsDir {
			b.WriteString(`<container id="` + upnp.Escape(o.ID) + `" parentID="` + upnp.Escape(o.ParentID) +
				`" restricted="1" searchable="0">`)
			b.WriteString(`<dc:title>` + upnp.Escape(o.Title) + `</dc:title>`)
			b.WriteString(`<upnp:class>object.container.storageFolder</upnp:class>`)
			b.WriteString(`</container>`)
			continue
		}
		url := mediaURL(base, o.ID, o.Path)
		b.WriteString(`<item id="` + upnp.Escape(o.ID) + `" parentID="` + upnp.Escape(o.ParentID) + `" restricted="1">`)
		b.WriteString(`<dc:title>` + upnp.Escape(o.Title) + `</dc:title>`)
		b.WriteString(`<upnp:class>` + o.Type.Kind.UPnPClass() + `</upnp:class>`)
		if !o.ModTime.IsZero() {
			b.WriteString(`<dc:date>` + o.ModTime.Format("2006-01-02T15:04:05") + `</dc:date>`)
		}
		b.WriteString(`<res protocolInfo="` + upnp.Escape(o.Type.ProtocolInfo()) + `" size="` +
			strconv.FormatInt(o.Size, 10) + `">` + upnp.Escape(url) + `</res>`)
		if o.SubID != "" {
			sub := base + "/media/" + o.SubID + ".srt"
			b.WriteString(`<res protocolInfo="http-get:*:text/srt:*">` + upnp.Escape(sub) + `</res>`)
			b.WriteString(`<sec:CaptionInfoEx sec:type="srt">` + upnp.Escape(sub) + `</sec:CaptionInfoEx>`)
		}
		b.WriteString(`</item>`)
	}
	b.WriteString(`</DIDL-Lite>`)
	return b.String()
}
