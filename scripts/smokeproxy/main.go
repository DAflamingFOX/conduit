// Command smokeproxy is the loopback-only browser harness for smoke-compose.sh.
package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

const host = "127.0.0.1:18650"

// Keep the bootstrap secret out of requests, referrers and subsequent history.
const bootstrapPage = `<!doctype html><title>Smoke session</title><script>
const key = location.hash.slice(1);
history.replaceState(null, '', '/');
fetch('/bootstrap', {method:'POST', body:key}).then(r => {
  if (r.ok) location.replace('/'); else document.body.textContent = 'Bootstrap denied';
});
</script><body></body>`

func secret() string {
	var b [32]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func main() {
	root := os.Args[1]
	token, err := os.ReadFile(filepath.Join(root, "proxy-token"))
	if err != nil {
		log.Fatal(err)
	}
	proxyToken := strings.TrimSpace(string(token))
	upstream, _ := url.Parse("http://127.0.0.1:18649")
	proxy := httputil.NewSingleHostReverseProxy(upstream)
	// Inject credentials only after hop-by-hop and forwarding headers are stripped.
	proxy.Director = nil
	proxy.Rewrite = func(r *httputil.ProxyRequest) {
		r.SetURL(upstream)
		r.Out.Host = host
		r.Out.Header.Del("Cookie")
		r.Out.Header.Set("X-Conduit-User", "pilot")
		r.Out.Header.Set("X-Conduit-Proxy-Token", proxyToken)
	}
	key, session := secret(), secret()
	var used atomic.Bool
	active, revoke := signal.NotifyContext(context.Background(), syscall.SIGUSR1)
	defer revoke()
	server := http.Server{ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: time.Minute}
	server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		if r.Host != host || r.URL.IsAbs() || active.Err() != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/bootstrap" {
			if r.Method == "GET" {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				io.WriteString(w, bootstrapPage)
				return
			}
			if r.Method == "POST" && r.Header.Get("Origin") == "http://"+host {
				body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, int64(len(key))))
				if err == nil && subtle.ConstantTimeCompare(body, []byte(key)) == 1 && used.CompareAndSwap(false, true) {
					http.SetCookie(w, &http.Cookie{Name: "smoke", Value: session, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
					w.WriteHeader(http.StatusNoContent)
					return
				}
			}
			w.WriteHeader(http.StatusForbidden)
			return
		}
		cookie, err := r.Cookie("smoke")
		if err != nil || subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(session)) != 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/worker/") || (r.Method != "GET" && r.Method != "HEAD" && r.Header.Get("Origin") != "http://"+host) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		// Ending a session also interrupts an already streaming EventSource.
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		stop := context.AfterFunc(active, cancel)
		defer stop()
		proxy.ServeHTTP(w, r.WithContext(ctx))
	})
	ln, err := net.Listen("tcp4", host)
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "bootstrap.url"), []byte("http://"+host+"/bootstrap#"+key+"\n"), 0600); err != nil {
		log.Fatal(err)
	}
	io.WriteString(os.Stdout, "ready\n")
	log.Fatal(server.Serve(ln))
}
