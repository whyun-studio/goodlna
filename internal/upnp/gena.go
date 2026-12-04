package upnp

import (
	"crypto/rand"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/whyun-studio/goodlna/internal/i18n"
)

// Subscriptions implements GENA for one service: SUBSCRIBE / renew /
// UNSUBSCRIBE, the initial event, and NOTIFY on change. Each subscriber gets
// its events in order with an increasing SEQ.
type Subscriptions struct {
	log    *slog.Logger
	client *http.Client
	server string

	mu   sync.Mutex
	subs map[string]*subscriber
}

type subscriber struct {
	sid       string
	callbacks []string
	expires   time.Time

	mu  sync.Mutex // serializes NOTIFYs to this subscriber
	seq uint32
}

const (
	maxTimeout     = 1800 * time.Second
	defaultTimeout = 1800 * time.Second
)

func NewSubscriptions(log *slog.Logger, server string) *Subscriptions {
	return &Subscriptions{
		log:    log,
		client: &http.Client{Timeout: 5 * time.Second},
		server: server,
		subs:   map[string]*subscriber{},
	}
}

// Handle serves SUBSCRIBE and UNSUBSCRIBE. initial returns the full set of
// evented variables for the first NOTIFY.
func (s *Subscriptions) Handle(w http.ResponseWriter, r *http.Request, initial func() []KV) {
	switch r.Method {
	case "SUBSCRIBE":
		timeout := parseTimeout(r.Header.Get("TIMEOUT"))
		if sid := r.Header.Get("SID"); sid != "" { // renewal
			if r.Header.Get("CALLBACK") != "" || r.Header.Get("NT") != "" {
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			s.mu.Lock()
			sub, ok := s.subs[sid]
			if ok {
				sub.expires = time.Now().Add(timeout)
			}
			s.mu.Unlock()
			if !ok {
				http.Error(w, "precondition failed", http.StatusPreconditionFailed)
				return
			}
			s.writeAccepted(w, sid, timeout)
			return
		}
		cbs := parseCallbacks(r.Header.Get("CALLBACK"))
		if len(cbs) == 0 || r.Header.Get("NT") != "upnp:event" {
			http.Error(w, "precondition failed", http.StatusPreconditionFailed)
			return
		}
		sub := &subscriber{sid: "uuid:" + newUUID(), callbacks: cbs, expires: time.Now().Add(timeout)}
		s.mu.Lock()
		s.subs[sub.sid] = sub
		s.mu.Unlock()
		s.writeAccepted(w, sub.sid, timeout)
		s.log.Debug(i18n.T("GENA 订阅", "GENA subscribe"), "path", r.URL.Path, "sid", sub.sid, "callback", cbs[0], "ua", r.UserAgent())
		go func() {
			time.Sleep(100 * time.Millisecond) // let the client handle the SUBSCRIBE response first
			s.send(sub, initial())
		}()
	case "UNSUBSCRIBE":
		s.mu.Lock()
		_, ok := s.subs[r.Header.Get("SID")]
		delete(s.subs, r.Header.Get("SID"))
		s.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		w.WriteHeader(http.StatusOK)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *Subscriptions) writeAccepted(w http.ResponseWriter, sid string, timeout time.Duration) {
	h := w.Header()
	h["SID"] = []string{sid}
	h["TIMEOUT"] = []string{"Second-" + strconv.Itoa(int(timeout/time.Second))}
	h.Set("Server", s.server)
	h.Set("Content-Length", "0")
	w.WriteHeader(http.StatusOK)
}

// Notify sends props to every live subscriber (asynchronously).
func (s *Subscriptions) Notify(props []KV) {
	for _, sub := range s.live() {
		go s.send(sub, props)
	}
}

// NotifyAndWait is Notify, but waits up to timeout for the deliveries. Used
// on shutdown, where async sends would be cut off by the exit.
func (s *Subscriptions) NotifyAndWait(props []KV, timeout time.Duration) {
	var wg sync.WaitGroup
	for _, sub := range s.live() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.send(sub, props)
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(timeout):
	}
}

// live drops expired subscriptions and returns the rest.
func (s *Subscriptions) live() []*subscriber {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	var live []*subscriber
	for sid, sub := range s.subs {
		if now.After(sub.expires) {
			delete(s.subs, sid)
			continue
		}
		live = append(live, sub)
	}
	return live
}

// Count returns the number of live subscriptions (for tests and logs).
func (s *Subscriptions) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.subs)
}

func (s *Subscriptions) send(sub *subscriber, props []KV) {
	sub.mu.Lock()
	defer sub.mu.Unlock()
	seq := sub.seq
	sub.seq++
	if sub.seq == 0 { // wraps to 1, never back to 0
		sub.seq = 1
	}

	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>` + "\n")
	b.WriteString(`<e:propertyset xmlns:e="urn:schemas-upnp-org:event-1-0">`)
	for _, p := range props {
		b.WriteString(`<e:property><` + p.K + `>` + Escape(p.V) + `</` + p.K + `></e:property>`)
	}
	b.WriteString(`</e:propertyset>`)
	body := b.String()

	for _, cb := range sub.callbacks {
		req, err := http.NewRequest("NOTIFY", cb, strings.NewReader(body))
		if err != nil {
			continue
		}
		req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
		req.Header["NT"] = []string{"upnp:event"}
		req.Header["NTS"] = []string{"upnp:propchange"}
		req.Header["SID"] = []string{sub.sid}
		req.Header["SEQ"] = []string{strconv.FormatUint(uint64(seq), 10)}
		resp, err := s.client.Do(req)
		if err != nil {
			s.log.Debug(i18n.T("GENA NOTIFY 失败", "GENA NOTIFY failed"), "callback", cb, "err", err)
			continue
		}
		resp.Body.Close()
		return // delivered to the first working callback
	}
}

// parseCallbacks parses `<http://a/path><http://b/path>`.
func parseCallbacks(h string) []string {
	var out []string
	for {
		start := strings.IndexByte(h, '<')
		if start < 0 {
			return out
		}
		end := strings.IndexByte(h[start:], '>')
		if end < 0 {
			return out
		}
		u := h[start+1 : start+end]
		if strings.HasPrefix(u, "http://") {
			out = append(out, u)
		}
		h = h[start+end+1:]
	}
}

func parseTimeout(h string) time.Duration {
	h = strings.TrimSpace(strings.ToLower(h))
	if n, err := strconv.Atoi(strings.TrimPrefix(h, "second-")); err == nil && n > 0 {
		return min(time.Duration(n)*time.Second, maxTimeout)
	}
	return defaultTimeout
}

func newUUID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
