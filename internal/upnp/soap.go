// Package upnp holds the pieces shared by the MediaServer and MediaRenderer:
// SOAP control parsing/serialization, XML escaping and GENA eventing.
package upnp

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/whyun-studio/goodlna/internal/i18n"
)

// Request is a parsed UPnP control request.
type Request struct {
	Action string
	Args   map[string]string
}

// UPnP error codes.
const (
	ErrInvalidAction      = 401
	ErrInvalidArgs        = 402
	ErrActionFailed       = 501
	ErrNoSuchObject       = 701 // ContentDirectory
	ErrTransitionNA       = 701 // AVTransport: transition not available
	ErrNoContents         = 702
	ErrSeekModeNotSupport = 710
	ErrIllegalSeekTarget  = 711
	ErrInvalidInstanceID  = 718
	ErrCannotProcess      = 720
)

// Error is a UPnP fault returned to the control point.
type Error struct {
	Code int
	Desc string
}

func (e *Error) Error() string { return e.Desc }

// KV is one output argument or evented property, in order.
type KV struct{ K, V string }

// ParseSOAP extracts the action element under s:Body and its argument values.
// Namespace prefixes are ignored. soapAction (the SOAPACTION header) is used
// when the body has no action element.
func ParseSOAP(r io.Reader, soapAction string) (Request, error) {
	req := Request{Args: map[string]string{}}
	dec := xml.NewDecoder(io.LimitReader(r, 1<<20))
	dec.CharsetReader = func(_ string, in io.Reader) (io.Reader, error) { return in, nil }

	depth, bodyDepth := 0, -1
	var cur string
	var text strings.Builder
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return req, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			switch {
			case bodyDepth < 0 && t.Name.Local == "Body":
				bodyDepth = depth
			case bodyDepth >= 0 && depth == bodyDepth+1:
				req.Action = t.Name.Local
			case bodyDepth >= 0 && depth == bodyDepth+2:
				cur = t.Name.Local
				text.Reset()
			}
		case xml.CharData:
			if cur != "" {
				text.Write(t)
			}
		case xml.EndElement:
			if bodyDepth >= 0 && depth == bodyDepth+2 && cur != "" {
				req.Args[cur] = text.String()
				cur = ""
			}
			depth--
		}
	}
	if req.Action == "" {
		if _, a, ok := strings.Cut(strings.Trim(soapAction, `" `), "#"); ok {
			req.Action = a
		}
	}
	if req.Action == "" {
		return req, errors.New(i18n.T("SOAP 请求里没有 action", "SOAP request has no action"))
	}
	return req, nil
}

// WriteSOAP writes a successful action response.
func WriteSOAP(w http.ResponseWriter, serviceType, action string, out []KV) {
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>` + "\n")
	b.WriteString(`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body>`)
	b.WriteString(`<u:` + action + `Response xmlns:u="` + serviceType + `">`)
	for _, p := range out {
		b.WriteString("<" + p.K + ">" + Escape(p.V) + "</" + p.K + ">")
	}
	b.WriteString(`</u:` + action + `Response></s:Body></s:Envelope>`)
	h := w.Header()
	h.Set("Content-Type", `text/xml; charset="utf-8"`)
	h["EXT"] = []string{""}
	w.Write(b.Bytes())
}

// WriteFault writes a UPnP error response (HTTP 500).
func WriteFault(w http.ResponseWriter, e *Error) {
	w.Header().Set("Content-Type", `text/xml; charset="utf-8"`)
	w.WriteHeader(http.StatusInternalServerError)
	io.WriteString(w, `<?xml version="1.0" encoding="utf-8"?>`+"\n"+
		`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body>`+
		`<s:Fault><faultcode>s:Client</faultcode><faultstring>UPnPError</faultstring><detail>`+
		`<UPnPError xmlns="urn:schemas-upnp-org:control-1-0"><errorCode>`+strconv.Itoa(e.Code)+`</errorCode>`+
		`<errorDescription>`+Escape(e.Desc)+`</errorDescription></UPnPError>`+
		`</detail></s:Fault></s:Body></s:Envelope>`)
}

// ActionFunc handles one control request.
type ActionFunc func(r *http.Request, req Request) ([]KV, error)

// ControlHandler adapts an ActionFunc to HTTP: parse, dispatch, reply or fault.
func ControlHandler(serviceType string, fn ActionFunc, debug func(msg string, args ...any)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, err := ParseSOAP(r.Body, r.Header.Get("SOAPACTION"))
		if err != nil {
			debug(i18n.T("SOAP 解析失败", "SOAP parse failed"), "err", err, "ua", r.UserAgent())
			WriteFault(w, &Error{ErrInvalidAction, "Invalid Action"})
			return
		}
		out, err := fn(r, req)
		if err != nil {
			var ue *Error
			if !errors.As(err, &ue) {
				ue = &Error{ErrActionFailed, err.Error()}
			}
			debug(i18n.T("SOAP 错误", "SOAP error"), "action", req.Action, "args", req.Args, "code", ue.Code, "desc", ue.Desc)
			WriteFault(w, ue)
			return
		}
		WriteSOAP(w, serviceType, req.Action, out)
	}
}

var xmlReplacer = strings.NewReplacer(
	"&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;",
)

// Escape escapes text and attribute values and drops characters that are not
// allowed in XML 1.0 at all (they make some TVs reject the whole page).
func Escape(s string) string {
	if strings.IndexFunc(s, invalidXMLRune) >= 0 {
		s = strings.Map(func(r rune) rune {
			if invalidXMLRune(r) {
				return -1
			}
			return r
		}, s)
	}
	return xmlReplacer.Replace(s)
}

func invalidXMLRune(r rune) bool {
	switch {
	case r == 0x9 || r == 0xA || r == 0xD:
		return false
	case r < 0x20, r == 0xFFFE, r == 0xFFFF, r == 0xFFFD:
		return true
	}
	return false
}
