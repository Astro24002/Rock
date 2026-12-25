package httpapi

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// This adapter is only for the single-cluster trial. Rock APIs never use its token.
func registerHeadlamp(router *gin.Engine, d Dependencies) {
	upstream, err := url.Parse(d.HeadlampURL)
	configured, originErr := url.Parse(d.PublicOrigin)
	if err != nil || originErr != nil || d.Accounts == nil || d.Identity == nil || d.Teams == nil || (d.PublicOrigin != "" && configured.Host == "") ||
		upstream.Hostname() == "" || upstream.User != nil || upstream.Path != "" || upstream.RawQuery != "" ||
		upstream.Fragment != "" || (upstream.Scheme != "http" && upstream.Scheme != "https") {
		router.Any("/headlamp/*path", func(c *gin.Context) { c.Status(http.StatusServiceUnavailable) })
		return
	}
	proxyOrigin := func(r *http.Request) *url.URL {
		if d.PublicOrigin != "" {
			return configured
		}
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		return &url.URL{Scheme: scheme, Host: r.Host}
	}
	transport := &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 4 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ResponseHeaderTimeout: 20 * time.Second, TLSHandshakeTimeout: 5 * time.Second,
		IdleConnTimeout: 60 * time.Second, MaxIdleConnsPerHost: 10,
	}
	// Embedded requests do not carry X-Rock-CSRF. Require the exact browser origin
	// before reusing the normal cookie-only authentication and active-user check.
	guard := func(c *gin.Context) {
		r := c.Request
		origin := proxyOrigin(r)
		upgrade := r.Header.Get("Upgrade")
		site := r.Header.Get("Sec-Fetch-Site")
		requireOrigin := upgrade != "" || (r.Method != "GET" && r.Method != "HEAD")
		for _, protocols := range r.Header.Values("Sec-WebSocket-Protocol") {
			if strings.Contains(strings.ToLower(protocols), ".authorization.k8s.io.") {
				c.AbortWithStatus(http.StatusForbidden)
				return
			}
		}
		if r.Host == "" || r.Host != origin.Host || (site != "" && site != "same-origin" && site != "none") ||
			(upgrade != "" && !strings.EqualFold(upgrade, "websocket")) ||
			((requireOrigin || len(r.Header.Values("Origin")) != 0) && (len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != origin.String())) ||
			strings.Contains(r.URL.Path, `\`) || path.Clean(r.URL.Path) != strings.TrimSuffix(r.URL.Path, "/") {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		r.Header.Set("X-Rock-CSRF", "1")
	}
	proxy := func(c *gin.Context) {
		r := c.Request
		origin := proxyOrigin(r)
		current := sessionFrom(c)
		// A valid browser session no longer implies business membership.
		hasTeam := func(ctx context.Context) bool {
			members, err := d.Teams.ListEffectiveMemberships(ctx, current.Principal.Subject)
			return err == nil && len(members) != 0
		}
		if !hasTeam(r.Context()) {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		raw, _ := c.Cookie(browserCookie)
		token, err := headlampToken(d.HeadlampTokenFile)
		if err != nil {
			c.Header("X-Rock-Headlamp", "missing-token")
			c.Status(http.StatusServiceUnavailable)
			return
		}
		ctx, cancel := context.WithDeadline(r.Context(), current.Principal.ExpiresAt)
		defer cancel()
		// HTTP watch/log responses may outlive the normal 30s server write timeout.
		if r.Method == "GET" && (r.URL.Query().Get("watch") == "true" || r.URL.Query().Get("follow") == "true") {
			_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Time{})
		}
		go monitorHeadlamp(ctx, cancel, 5*time.Second, func(check context.Context) bool {
			p, err := d.Accounts.Authenticate(check, raw)
			if err != nil || p.Subject != current.Principal.Subject {
				return false
			}
			if _, err := d.Identity.ResolveActiveUser(check, p.Subject); err != nil || !hasTeam(check) {
				return false
			}
			next, err := headlampToken(d.HeadlampTokenFile)
			return err == nil && next == token
		})
		p := httputil.ReverseProxy{
			Transport: transport, ErrorLog: log.New(io.Discard, "", 0), FlushInterval: -1,
			Rewrite: func(p *httputil.ProxyRequest) {
				p.SetURL(upstream)
				p.Out.Host = origin.Host
				// Only pass protocol headers. No cookies, cluster overrides, impersonation or proxy identity from the client.
				headers := http.Header{}
				for _, key := range []string{"Accept", "Accept-Encoding", "Accept-Language", "Content-Type", "Origin", "User-Agent", "Connection", "Upgrade", "Sec-WebSocket-Key", "Sec-WebSocket-Version", "Sec-WebSocket-Extensions", "Sec-WebSocket-Protocol"} {
					for _, v := range p.Out.Header.Values(key) {
						headers.Add(key, v)
					}
				}
				headers.Set("X-Forwarded-Proto", origin.Scheme)
				headers.Set("X-Forwarded-User", current.User.ID.String())
				headers.Set("X-Forwarded-Id-Token", token)
				p.Out.Header = headers
				p.Out.Trailer = nil
			},
			ModifyResponse: func(res *http.Response) error {
				if location := res.Header.Get("Location"); location != "" {
					dest, err := url.Parse(location)
					if err != nil || dest.IsAbs() || dest.Host != "" || !strings.HasPrefix(path.Clean(dest.Path), "/headlamp/") || strings.Contains(dest.Path, `\`) {
						return errors.New("unexpected redirect")
					}
				}
				for _, key := range []string{"Set-Cookie", "Access-Control-Allow-Origin", "Access-Control-Allow-Credentials", "X-Forwarded-Id-Token", "Authorization", "Cache-Control"} {
					res.Header.Del(key)
				}
				res.Header.Set("Referrer-Policy", "no-referrer")
				res.Header.Set("X-Content-Type-Options", "nosniff")
				res.Header.Add("Content-Security-Policy", "frame-ancestors 'self'")
				return nil
			},
			ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) { w.WriteHeader(http.StatusServiceUnavailable) },
		}
		p.ServeHTTP(c.Writer, r.WithContext(ctx))
	}
	for _, method := range []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE"} {
		router.Handle(method, "/headlamp/*path", guard, authenticationMiddleware(nil, d.Identity, d.Accounts, d.PublicOrigin), proxy)
	}
}

func headlampToken(file string) (string, error) {
	b, err := os.ReadFile(file)
	token := strings.TrimSpace(string(b))
	if err != nil || token == "" || strings.ContainsAny(token, " \t\r\n") {
		return "", errors.New("headlamp token unavailable")
	}
	return token, nil
}

func monitorHeadlamp(ctx context.Context, cancel context.CancelFunc, interval time.Duration, valid func(context.Context) bool) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			check, stop := context.WithTimeout(ctx, 2*time.Second)
			ok := valid(check)
			stop()
			if !ok {
				cancel()
				return
			}
		}
	}
}
