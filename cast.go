package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/whyun-studio/goodlna/internal/control"
	"github.com/whyun-studio/goodlna/internal/media"
	"github.com/whyun-studio/goodlna/internal/netif"
	"github.com/whyun-studio/goodlna/internal/upnp"
)

const castUsage = `用法: goodlna cast <命令> [-to 名字] [参数]

  list                     列出局域网里的投屏接收端（MediaRenderer）
  play [-title T] <URL|文件> 推送并播放；本地文件会临时开一个 HTTP 服务，按 Ctrl+C 结束
  pause | resume | stop    暂停 / 继续 / 停止
  seek <H:MM:SS|秒>         跳转
  volume <0-100>           音量
  status                   当前状态和进度

  -to 名字   按名字（子串，不区分大小写）选择接收端；只有一个时可省略
  选项要写在参数前面，例如: goodlna cast play -to 投屏 http://...`

func runCast(args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "help" {
		fmt.Println(castUsage)
		return nil
	}
	verb := args[0]
	fs := flag.NewFlagSet("goodlna cast "+verb, flag.ExitOnError)
	to := fs.String("to", "", "接收端名字（子串）")
	title := fs.String("title", "", "play: 显示的标题")
	wait := fs.Duration("wait", 2*time.Second, "搜索等待时间")
	all := fs.Bool("all-ifaces", false, "在所有启用的网卡上搜索")
	fs.Usage = func() { fmt.Println(castUsage) }
	fs.Parse(args[1:])
	rest := fs.Args()

	ifaces, err := searchIfaces(*all)
	if err != nil {
		return err
	}
	rs, err := control.Discover(context.Background(), ifaces, *wait)
	if err != nil {
		return err
	}
	if verb == "list" {
		if len(rs) == 0 {
			fmt.Println("没有找到投屏接收端。")
		}
		for _, r := range rs {
			fmt.Printf("%s\n  %s\n  %s\n", r.Name, r.Location, r.Server)
		}
		return nil
	}
	r, err := pick(rs, *to)
	if err != nil {
		return err
	}

	switch verb {
	case "play":
		if len(rest) != 1 {
			return errors.New("play 需要一个 URL 或文件路径")
		}
		return castPlay(r, ifaces, rest[0], *title)
	case "pause":
		_, err = r.AVT("Pause")
	case "resume":
		_, err = r.AVT("Play", upnp.KV{K: "Speed", V: "1"})
	case "stop":
		_, err = r.AVT("Stop")
	case "seek":
		if len(rest) != 1 {
			return errors.New("seek 需要一个时间，如 0:01:30")
		}
		target := rest[0]
		if n, err := strconv.Atoi(target); err == nil {
			target = fmt.Sprintf("%d:%02d:%02d", n/3600, n/60%60, n%60)
		}
		_, err = r.AVT("Seek", upnp.KV{K: "Unit", V: "REL_TIME"}, upnp.KV{K: "Target", V: target})
	case "volume":
		if len(rest) != 1 {
			return errors.New("volume 需要 0-100")
		}
		_, err = r.RC("SetVolume", upnp.KV{K: "DesiredVolume", V: rest[0]})
	case "status":
		return castStatus(r)
	default:
		return fmt.Errorf("未知命令 %q\n\n%s", verb, castUsage)
	}
	if err == nil {
		fmt.Printf("%s: %s 完成\n", r.Name, verb)
	}
	return err
}

func pick(rs []control.Renderer, to string) (control.Renderer, error) {
	var hits []control.Renderer
	for _, r := range rs {
		if to == "" || strings.Contains(strings.ToLower(r.Name), strings.ToLower(to)) {
			hits = append(hits, r)
		}
	}
	switch {
	case len(hits) == 1:
		return hits[0], nil
	case len(hits) == 0:
		return control.Renderer{}, fmt.Errorf("没有找到匹配 %q 的接收端（共发现 %d 个，用 goodlna cast list 查看）", to, len(rs))
	}
	var names []string
	for _, h := range hits {
		names = append(names, h.Name)
	}
	return control.Renderer{}, fmt.Errorf("有多个接收端，用 -to 指定: %s", strings.Join(names, " / "))
}

func castStatus(r control.Renderer) error {
	ti, err := r.AVT("GetTransportInfo")
	if err != nil {
		return err
	}
	pi, err := r.AVT("GetPositionInfo")
	if err != nil {
		return err
	}
	fmt.Printf("%s\n  状态: %s (%s)\n  进度: %s / %s\n  地址: %s\n",
		r.Name, ti["CurrentTransportState"], ti["CurrentTransportStatus"], pi["RelTime"], pi["TrackDuration"], pi["TrackURI"])
	if vol, err := r.RC("GetVolume"); err == nil {
		fmt.Printf("  音量: %s\n", vol["CurrentVolume"])
	}
	return nil
}

func castPlay(r control.Renderer, ifaces []netif.Iface, target, title string) error {
	if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") {
		if title == "" {
			title = target
		}
		return sendPlay(r, target, title, "")
	}

	// A local file: serve it over HTTP from the interface facing the renderer.
	abs, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	if st, err := os.Stat(abs); err != nil || st.IsDir() {
		return fmt.Errorf("%s 不是 URL，也不是文件", target)
	}
	loc, err := url.Parse(r.Location)
	if err != nil {
		return err
	}
	ifc, ok := netif.ForPeer(ifaces, net.ParseIP(loc.Hostname()))
	if !ok {
		return errors.New("找不到通往接收端的网卡")
	}
	ln, err := net.Listen("tcp4", ifc.IP.String()+":0")
	if err != nil {
		return err
	}
	typ, known := media.Lookup(abs)
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, req *http.Request) {
		if known {
			w.Header().Set("Content-Type", typ.Mime)
			w.Header()["contentFeatures.dlna.org"] = []string{typ.ContentFeatures()}
			w.Header()["transferMode.dlna.org"] = []string{typ.TransferMode()}
		}
		http.ServeFile(w, req, abs)
	})
	go http.Serve(ln, mux)

	u := fmt.Sprintf("http://%s/%s", ln.Addr(), url.PathEscape(filepath.Base(abs)))
	if title == "" {
		title = strings.TrimSuffix(filepath.Base(abs), filepath.Ext(abs))
	}
	mime := "video/mp4"
	if known {
		mime = typ.Mime
	}
	if err := sendPlay(r, u, title, mime); err != nil {
		return err
	}
	fmt.Printf("正在提供 %s\n按 Ctrl+C 停止播放并退出。\n", u)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	<-ctx.Done()
	r.AVT("Stop")
	return nil
}

func sendPlay(r control.Renderer, uri, title, mime string) error {
	meta := ""
	if mime == "" {
		mime = "*"
	}
	meta = `<DIDL-Lite xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/">` +
		`<item id="1" parentID="0" restricted="1"><dc:title>` + upnp.Escape(title) + `</dc:title>` +
		`<upnp:class>object.item.videoItem</upnp:class>` +
		`<res protocolInfo="http-get:*:` + upnp.Escape(mime) + `:*">` + upnp.Escape(uri) + `</res></item></DIDL-Lite>`
	if _, err := r.AVT("SetAVTransportURI", upnp.KV{K: "CurrentURI", V: uri}, upnp.KV{K: "CurrentURIMetaData", V: meta}); err != nil {
		return err
	}
	if _, err := r.AVT("Play", upnp.KV{K: "Speed", V: "1"}); err != nil {
		return err
	}
	fmt.Printf("已投到 %s: %s\n", r.Name, title)
	return nil
}
