package upnp

import (
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"
)

// XMLFile serves a static XML document.
func XMLFile(body []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", `text/xml; charset="utf-8"`)
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.Write(body)
	}
}

// BaseURL is the address the client used to reach us, so URLs we hand out are
// reachable from that client whatever interface it is on.
func BaseURL(r *http.Request) string {
	return "http://" + r.Host
}

type statusRecorder struct {
	http.ResponseWriter
	code int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.code = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// ReadFrom keeps net/http's sendfile/TransmitFile fast path for media copies.
func (r *statusRecorder) ReadFrom(src io.Reader) (int64, error) {
	if rf, ok := r.ResponseWriter.(io.ReaderFrom); ok {
		return rf.ReadFrom(src)
	}
	return io.Copy(r.ResponseWriter, src)
}

// LogRequests sets the Server header and logs every request at debug level.
func LogRequests(next http.Handler, server string, log *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Server", server)
		rec := &statusRecorder{ResponseWriter: w, code: http.StatusOK}
		t0 := time.Now()
		next.ServeHTTP(rec, r)
		log.Debug("HTTP", "method", r.Method, "path", r.URL.Path, "status", rec.code,
			"range", r.Header.Get("Range"), "from", r.RemoteAddr, "ua", r.UserAgent(),
			"dur", time.Since(t0).Round(time.Millisecond))
	})
}

// ServerHeader is the SERVER value used in SSDP and HTTP.
func ServerHeader(version string) string {
	return "Windows/10.0 UPnP/1.0 goodlna/" + version
}
