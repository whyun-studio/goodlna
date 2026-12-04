package dms

import (
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/whyun-studio/goodlna/internal/config"
	"github.com/whyun-studio/goodlna/internal/i18n"
	"github.com/whyun-studio/goodlna/internal/media"
	"github.com/whyun-studio/goodlna/internal/upnp"
)

// Server serves everything a DLNA client fetches from the MediaServer.
type Server struct {
	dev        *Device
	tree       *media.Tree
	shares     []config.Share
	log        *slog.Logger
	sourceInfo string
	cdsEvents  *upnp.Subscriptions
	cmsEvents  *upnp.Subscriptions
}

func NewServer(dev *Device, tree *media.Tree, shares []config.Share, log *slog.Logger) *Server {
	return &Server{
		dev:        dev,
		tree:       tree,
		shares:     shares,
		log:        log,
		sourceInfo: media.SourceProtocolInfo(),
		cdsEvents:  upnp.NewSubscriptions(log, dev.Server()),
		cmsEvents:  upnp.NewSubscriptions(log, dev.Server()),
	}
}

// Register adds the MediaServer routes to mux (at the root).
func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET "+DescPath, upnp.XMLFile(s.dev.descXML()))
	mux.HandleFunc("GET /scpd/ContentDirectory.xml", upnp.XMLFile([]byte(cdsSCPD)))
	mux.HandleFunc("GET /scpd/ConnectionManager.xml", upnp.XMLFile([]byte(upnp.ConnectionManagerSCPD)))
	mux.HandleFunc("POST /ctl/ContentDirectory", upnp.ControlHandler(CDSType, s.contentDirectory, s.log.Debug))
	mux.HandleFunc("POST /ctl/ConnectionManager", upnp.ControlHandler(CMSType, s.connectionManager, s.log.Debug))
	mux.HandleFunc("/evt/ContentDirectory", func(w http.ResponseWriter, r *http.Request) {
		s.cdsEvents.Handle(w, r, func() []upnp.KV {
			return []upnp.KV{{K: "SystemUpdateID", V: "1"}}
		})
	})
	mux.HandleFunc("/evt/ConnectionManager", func(w http.ResponseWriter, r *http.Request) {
		s.cmsEvents.Handle(w, r, func() []upnp.KV {
			return []upnp.KV{{K: "SourceProtocolInfo", V: s.sourceInfo}, {K: "SinkProtocolInfo", V: ""}, {K: "CurrentConnectionIDs", V: "0"}}
		})
	})
	mux.HandleFunc("GET /media/{file}", s.media)
	mux.HandleFunc("GET /{$}", s.status)
}

// Handler returns a standalone handler (used by tests).
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.Register(mux)
	return mux
}

func (s *Server) contentDirectory(r *http.Request, req upnp.Request) ([]upnp.KV, error) {
	switch req.Action {
	case "Browse":
		return s.browse(r, req.Args)
	case "GetSearchCapabilities":
		return []upnp.KV{{K: "SearchCaps", V: ""}}, nil
	case "GetSortCapabilities":
		return []upnp.KV{{K: "SortCaps", V: ""}}, nil
	case "GetSystemUpdateID":
		return []upnp.KV{{K: "Id", V: "1"}}, nil
	}
	return nil, &upnp.Error{Code: upnp.ErrInvalidAction, Desc: "Invalid Action"}
}

func (s *Server) browse(r *http.Request, args map[string]string) ([]upnp.KV, error) {
	id := args["ObjectID"]
	start, err1 := parseUint(args["StartingIndex"])
	count, err2 := parseUint(args["RequestedCount"])
	if id == "" || err1 != nil || err2 != nil {
		return nil, &upnp.Error{Code: upnp.ErrInvalidArgs, Desc: "Invalid Args"}
	}
	noSuch := &upnp.Error{Code: upnp.ErrNoSuchObject, Desc: "No such object"}

	var objs []media.Object
	total := 0
	switch args["BrowseFlag"] {
	case "BrowseMetadata":
		o, err := s.tree.Get(id)
		if err != nil {
			return nil, noSuch
		}
		objs, total = []media.Object{o}, 1
	case "BrowseDirectChildren":
		all, err := s.tree.Children(id)
		if err != nil {
			return nil, noSuch
		}
		total = len(all)
		start = min(start, len(all))
		end := len(all)
		if count > 0 && start+count < end {
			end = start + count
		}
		objs = all[start:end]
	default:
		return nil, &upnp.Error{Code: upnp.ErrInvalidArgs, Desc: "Invalid Args"}
	}
	s.log.Debug("Browse", "id", id, "flag", args["BrowseFlag"], "start", start, "count", count,
		"returned", len(objs), "total", total, "ua", r.UserAgent())
	return []upnp.KV{
		{K: "Result", V: buildDIDL(objs, upnp.BaseURL(r))},
		{K: "NumberReturned", V: strconv.Itoa(len(objs))},
		{K: "TotalMatches", V: strconv.Itoa(total)},
		{K: "UpdateID", V: "1"},
	}, nil
}

func parseUint(s string) (int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	n, err := strconv.ParseUint(s, 10, 31)
	return int(n), err
}

func (s *Server) connectionManager(_ *http.Request, req upnp.Request) ([]upnp.KV, error) {
	switch req.Action {
	case "GetProtocolInfo":
		return []upnp.KV{{K: "Source", V: s.sourceInfo}, {K: "Sink", V: ""}}, nil
	case "GetCurrentConnectionIDs":
		return []upnp.KV{{K: "ConnectionIDs", V: "0"}}, nil
	case "GetCurrentConnectionInfo":
		if strings.TrimSpace(req.Args["ConnectionID"]) != "0" {
			return nil, &upnp.Error{Code: 706, Desc: "Invalid connection reference"}
		}
		return []upnp.KV{
			{K: "RcsID", V: "-1"}, {K: "AVTransportID", V: "-1"}, {K: "ProtocolInfo", V: ""},
			{K: "PeerConnectionManager", V: ""}, {K: "PeerConnectionID", V: "-1"},
			{K: "Direction", V: "Output"}, {K: "Status", V: "OK"},
		}, nil
	}
	return nil, &upnp.Error{Code: upnp.ErrInvalidAction, Desc: "Invalid Action"}
}

// media streams a file. http.ServeContent does the Range work: single,
// open-ended and suffix ranges, 416 with "Content-Range: bytes */size", HEAD,
// If-Range. We only add the DLNA headers.
func (s *Server) media(w http.ResponseWriter, r *http.Request) {
	id, _, _ := strings.Cut(r.PathValue("file"), ".")
	path, typ, subID, err := s.tree.File(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if r.Header.Get("TimeSeekRange.dlna.org") != "" {
		// We only advertise byte seek (OP=01); time seek needs a duration index.
		http.Error(w, "time seek not supported", http.StatusNotAcceptable)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		s.log.Warn(i18n.T("打开文件失败", "cannot open file"), "path", path, "err", err)
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}

	h := w.Header()
	h.Set("Content-Type", typ.Mime)
	// DLNA header names are set verbatim: some TVs match them case-sensitively,
	// and Header.Set would canonicalize "transferMode.dlna.org".
	mode := r.Header.Get("transferMode.dlna.org")
	if mode == "" {
		mode = typ.TransferMode()
	}
	h["transferMode.dlna.org"] = []string{mode}
	if typ.Kind != media.KindSubtitle {
		h["contentFeatures.dlna.org"] = []string{typ.ContentFeatures()}
	}
	if subID != "" && r.Header.Get("getCaptionInfo.sec") == "1" {
		h["CaptionInfo.sec"] = []string{upnp.BaseURL(r) + "/media/" + subID + ".srt"}
	}
	http.ServeContent(w, r, "", st.ModTime(), f)
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	var b strings.Builder
	b.WriteString(`<!doctype html><meta charset="utf-8"><title>` + html.EscapeString(s.dev.FriendlyName) + `</title>`)
	b.WriteString(`<body style="font-family:system-ui;max-width:40em;margin:2em auto">`)
	b.WriteString(`<h1>` + html.EscapeString(s.dev.FriendlyName) + `</h1>`)
	fmt.Fprintf(&b, `<p>goodlna %s · UUID %s · BOOTID %d</p><h2>%s</h2><ul>`,
		html.EscapeString(s.dev.Version), s.dev.UUID, s.dev.BootID, i18n.T("共享目录", "Shared folders"))
	for _, sh := range s.shares {
		b.WriteString(`<li>` + html.EscapeString(sh.Name) + ` — <code>` + html.EscapeString(sh.Path) + `</code></li>`)
	}
	b.WriteString(`</ul><p><a href="` + DescPath + `">` + i18n.T("设备描述", "Device description") + ` desc.xml</a></p></body>`)
	w.Write([]byte(b.String()))
}
