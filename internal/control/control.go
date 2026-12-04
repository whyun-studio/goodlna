// Package control is a minimal UPnP AV control point: find MediaRenderers on
// the LAN and drive their AVTransport / RenderingControl services. It backs the
// "goodlna cast" command, which stands in for a phone when testing.
package control

import (
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/whyun-studio/goodlna/internal/i18n"
	"github.com/whyun-studio/goodlna/internal/netif"
	"github.com/whyun-studio/goodlna/internal/ssdp"
	"github.com/whyun-studio/goodlna/internal/upnp"
)

const (
	rendererType = "urn:schemas-upnp-org:device:MediaRenderer:1"
	avtType      = "urn:schemas-upnp-org:service:AVTransport:1"
	rcsType      = "urn:schemas-upnp-org:service:RenderingControl:1"
)

// Renderer is a discovered MediaRenderer.
type Renderer struct {
	Name     string
	Location string
	Server   string
	AVTURL   string // AVTransport control URL
	RCSURL   string // RenderingControl control URL
}

var client = &http.Client{Timeout: 5 * time.Second}

// Discover searches for MediaRenderers and fetches their descriptions.
func Discover(ctx context.Context, ifaces []netif.Iface, wait time.Duration) ([]Renderer, error) {
	rs, err := ssdp.Search(ctx, ifaces, rendererType, wait)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []Renderer
	for _, r := range rs {
		if r.Location == "" || seen[r.Location] {
			continue
		}
		seen[r.Location] = true
		d, err := fetch(r.Location)
		if err != nil {
			continue
		}
		d.Server = r.Server
		out = append(out, d)
	}
	return out, nil
}

type xmlDevice struct {
	DeviceType   string `xml:"deviceType"`
	FriendlyName string `xml:"friendlyName"`
	Services     []struct {
		ServiceType string `xml:"serviceType"`
		ControlURL  string `xml:"controlURL"`
	} `xml:"serviceList>service"`
	Devices []xmlDevice `xml:"deviceList>device"`
}

func fetch(location string) (Renderer, error) {
	resp, err := client.Get(location)
	if err != nil {
		return Renderer{}, err
	}
	defer resp.Body.Close()
	var root struct {
		URLBase string    `xml:"URLBase"`
		Device  xmlDevice `xml:"device"`
	}
	if err := xml.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&root); err != nil {
		return Renderer{}, err
	}
	base, err := url.Parse(location)
	if err != nil {
		return Renderer{}, err
	}
	if root.URLBase != "" {
		if b, err := url.Parse(root.URLBase); err == nil {
			base = b
		}
	}
	resolve := func(u string) string {
		ref, err := url.Parse(strings.TrimSpace(u))
		if err != nil {
			return ""
		}
		return base.ResolveReference(ref).String()
	}
	// The renderer may be the root device or an embedded one.
	var walk func(d xmlDevice) (Renderer, bool)
	walk = func(d xmlDevice) (Renderer, bool) {
		if strings.HasPrefix(d.DeviceType, "urn:schemas-upnp-org:device:MediaRenderer:") {
			r := Renderer{Name: d.FriendlyName, Location: location}
			for _, s := range d.Services {
				switch {
				case strings.HasPrefix(s.ServiceType, "urn:schemas-upnp-org:service:AVTransport:"):
					r.AVTURL = resolve(s.ControlURL)
				case strings.HasPrefix(s.ServiceType, "urn:schemas-upnp-org:service:RenderingControl:"):
					r.RCSURL = resolve(s.ControlURL)
				}
			}
			return r, r.AVTURL != ""
		}
		for _, c := range d.Devices {
			if r, ok := walk(c); ok {
				return r, true
			}
		}
		return Renderer{}, false
	}
	r, ok := walk(root.Device)
	if !ok {
		return Renderer{}, i18n.E("%s: 没有 AVTransport 服务", "%s: no AVTransport service", location)
	}
	return r, nil
}

// AVT calls an AVTransport action with InstanceID 0 prepended.
func (r *Renderer) AVT(action string, args ...upnp.KV) (map[string]string, error) {
	return call(r.AVTURL, avtType, action, append([]upnp.KV{{K: "InstanceID", V: "0"}}, args...))
}

// RC calls a RenderingControl action with InstanceID 0 and Channel Master.
func (r *Renderer) RC(action string, args ...upnp.KV) (map[string]string, error) {
	if r.RCSURL == "" {
		return nil, i18n.E("%s 没有 RenderingControl 服务", "%s has no RenderingControl service", r.Name)
	}
	return call(r.RCSURL, rcsType, action, append([]upnp.KV{{K: "InstanceID", V: "0"}, {K: "Channel", V: "Master"}}, args...))
}

func call(controlURL, serviceType, action string, args []upnp.KV) (map[string]string, error) {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>` + "\n" +
		`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body>` +
		`<u:` + action + ` xmlns:u="` + serviceType + `">`)
	for _, a := range args {
		b.WriteString("<" + a.K + ">" + upnp.Escape(a.V) + "</" + a.K + ">")
	}
	b.WriteString(`</u:` + action + `></s:Body></s:Envelope>`)

	req, err := http.NewRequest("POST", controlURL, strings.NewReader(b.String()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header.Set("SOAPACTION", `"`+serviceType+`#`+action+`"`)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		var f struct {
			Code int    `xml:"Body>Fault>detail>UPnPError>errorCode"`
			Desc string `xml:"Body>Fault>detail>UPnPError>errorDescription"`
		}
		if xml.Unmarshal(body, &f) == nil && f.Code != 0 {
			return nil, i18n.E("%s 失败: UPnP 错误 %d %s", "%s failed: UPnP error %d %s", action, f.Code, f.Desc)
		}
		return nil, i18n.E("%s 失败: HTTP %d", "%s failed: HTTP %d", action, resp.StatusCode)
	}
	parsed, err := upnp.ParseSOAP(strings.NewReader(string(body)), "")
	if err != nil {
		return nil, err
	}
	return parsed.Args, nil
}
