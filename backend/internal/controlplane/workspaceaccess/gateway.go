package workspaceaccess

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
)

type Gateway struct {
	Service   *Service
	Transport http.RoundTripper
}

func NewGateway(service *Service) *Gateway {
	return &Gateway{Service: service, Transport: &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ResponseHeaderTimeout: 15 * time.Second, IdleConnTimeout: 60 * time.Second, MaxIdleConns: 100,
	}}
}

func (g *Gateway) cookieName(id uuid.UUID) string {
	if strings.HasPrefix(g.Service.Config.URLTemplate, "https:") {
		return "__Host-rock_ide"
	}
	return "rock_ide_" + strings.ReplaceAll(id.String(), "-", "")
}

func gatewayError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Error(w, code+"\nReturn to the Rock console and reopen this Workspace.", status)
}

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/healthz" && r.Host == "127.0.0.1:8093" {
		w.WriteHeader(http.StatusOK)
		return
	}
	id, valid := g.Service.Config.WorkspaceHost(r.Host)
	if !valid {
		gatewayError(w, http.StatusNotFound, "WORKSPACE_HOST_INVALID")
		return
	}
	origin := g.Service.Config.Origin(id)
	if r.URL.Path == "/_rock/connect" {
		g.connect(w, r, id)
		return
	}
	websocket := strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
	if (r.Header.Get("Origin") != "" && r.Header.Get("Origin") != origin) ||
		(websocket && r.Header.Get("Origin") != origin) ||
		(r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("Sec-Fetch-Site") == "cross-site") {
		gatewayError(w, http.StatusForbidden, "WORKSPACE_ORIGIN_DENIED")
		return
	}
	cookie, err := r.Cookie(g.cookieName(id))
	if err != nil {
		gatewayError(w, http.StatusUnauthorized, "WORKSPACE_SESSION_REQUIRED")
		return
	}
	grant, target, _, err := g.Service.Resolve(r.Context(), id, cookie.Value)
	if err != nil {
		g.failure(w, err)
		return
	}
	if r.URL.Path == "/_rock/logout" {
		if r.Method != http.MethodPost || r.Header.Get("Origin") != origin {
			gatewayError(w, http.StatusForbidden, "WORKSPACE_ORIGIN_DENIED")
			return
		}
		if err = g.Service.Store.DeleteWorkspaceSession(r.Context(), Hash(cookie.Value)); err != nil {
			g.failure(w, err)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: g.cookieName(id), Path: "/", MaxAge: -1, HttpOnly: true, Secure: strings.HasPrefix(origin, "https:"), SameSite: http.SameSiteLaxMode})
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/_rock/") {
		gatewayError(w, http.StatusNotFound, "ROUTE_NOT_FOUND")
		return
	}
	ctx, cancel := context.WithDeadline(r.Context(), grant.ExpiresAt)
	defer cancel()
	if websocket {
		// Revoke established sockets too, instead of checking permission only at upgrade.
		go func() {
			ticker := time.NewTicker(10 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					check, stop := context.WithTimeout(ctx, 5*time.Second)
					current, endpoint, _, err := g.Service.Resolve(check, id, cookie.Value)
					stop()
					if err != nil || current.InstanceID != grant.InstanceID || current.AccessGeneration != grant.AccessGeneration || endpoint.Host != target.Host {
						cancel()
						return
					}
				}
			}
		}()
	}
	transport := g.Transport
	if net.ParseIP(target.Hostname()) != nil {
		guarded, err := g.podTransport(id, cookie.Value, grant, target)
		if err != nil {
			g.failure(w, err)
			return
		}
		defer guarded.CloseIdleConnections()
		transport = guarded
	}
	proxy := &httputil.ReverseProxy{
		Transport: transport, ErrorLog: log.New(io.Discard, "", 0), FlushInterval: -1,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(target)
			// Preserve the IDE origin for its own origin checks and relative redirects.
			p.Out.Host = r.Host
			p.Out.Header.Del("Authorization")
			p.Out.Header.Del("Proxy-Authorization")
			for key := range p.Out.Header {
				if strings.HasPrefix(strings.ToLower(key), "x-rock-") || strings.HasPrefix(strings.ToLower(key), "x-forwarded-") {
					p.Out.Header.Del(key)
				}
			}
			p.Out.Header.Del("Cookie")
			for _, c := range r.Cookies() {
				if !reservedCookie(c.Name) {
					p.Out.AddCookie(c)
				}
			}
			p.Out.Header.Set("X-Forwarded-Host", r.Host)
			p.Out.Header.Set("X-Forwarded-Proto", strings.SplitN(origin, ":", 2)[0])
		},
		ModifyResponse: func(response *http.Response) error {
			cookies := response.Cookies()
			response.Header.Del("Set-Cookie")
			for _, c := range cookies {
				if !reservedCookie(c.Name) && c.Domain == "" {
					response.Header.Add("Set-Cookie", c.String())
				}
			}
			response.Header.Del("Access-Control-Allow-Origin")
			response.Header.Del("Access-Control-Allow-Credentials")
			response.Header.Set("Referrer-Policy", "no-referrer")
			response.Header.Set("Cache-Control", "no-store")
			response.Header.Set("X-Content-Type-Options", "nosniff")
			response.Header.Set("X-Frame-Options", "DENY")
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			gatewayError(w, http.StatusBadGateway, "WORKSPACE_IDE_UNREACHABLE")
		},
	}
	proxy.ServeHTTP(w, r.WithContext(ctx))
}

// Pod IPs can be reassigned. Do not reuse pooled connections between Pod
// identities, and revalidate the current endpoint after dialing and before
// writing any proxied request bytes.
func (g *Gateway) podTransport(id uuid.UUID, token string, grant Grant, target *url.URL) (*http.Transport, error) {
	base, ok := g.Transport.(*http.Transport)
	if !ok {
		return nil, ErrNotReady
	}
	transport := base.Clone()
	transport.DisableKeepAlives = true
	transport.Proxy = nil
	dial := base.DialContext
	if dial == nil {
		dial = (&net.Dialer{Timeout: 5 * time.Second}).DialContext
	}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != target.Host {
			return nil, ErrNotReady
		}
		conn, err := dial(ctx, network, address)
		if err != nil {
			return nil, err
		}
		check, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		current, endpoint, _, err := g.Service.Resolve(check, id, token)
		if err != nil || current.InstanceID != grant.InstanceID || current.AccessGeneration != grant.AccessGeneration || endpoint.Host != target.Host {
			_ = conn.Close()
			return nil, ErrNotReady
		}
		return conn, nil
	}
	return transport, nil
}

func reservedCookie(name string) bool {
	return name == "__Host-rock_ide" || strings.HasPrefix(name, "rock_ide_")
}

func (g *Gateway) connect(w http.ResponseWriter, r *http.Request, id uuid.UUID) {
	if r.Method != http.MethodPost {
		gatewayError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED")
		return
	}
	if r.Header.Get("Origin") != g.Service.Config.ControlOrigin {
		gatewayError(w, http.StatusForbidden, "WORKSPACE_ORIGIN_DENIED")
		return
	}
	if r.URL.RawQuery != "" {
		gatewayError(w, http.StatusBadRequest, "INVALID_TICKET")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	if err := r.ParseForm(); err != nil || len(r.PostForm) != 1 || len(r.PostForm["ticket"]) != 1 {
		gatewayError(w, http.StatusBadRequest, "INVALID_TICKET")
		return
	}
	grant, token, err := g.Service.Exchange(r.Context(), id, r.PostForm.Get("ticket"))
	if err != nil {
		g.failure(w, err)
		return
	}
	_, _, path, err := g.Service.Resolve(r.Context(), id, token)
	if err != nil {
		_ = g.Service.Store.DeleteWorkspaceSession(r.Context(), Hash(token))
		g.failure(w, err)
		return
	}
	origin := g.Service.Config.Origin(id)
	http.SetCookie(w, &http.Cookie{Name: g.cookieName(id), Value: token, Path: "/", Expires: grant.ExpiresAt, HttpOnly: true, Secure: strings.HasPrefix(origin, "https:"), SameSite: http.SameSiteLaxMode})
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	// IDEPath is an initial entry path; subsequent paths are forwarded unchanged.
	http.Redirect(w, r, path, http.StatusSeeOther)
}

func (g *Gateway) failure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalidCredential):
		gatewayError(w, http.StatusUnauthorized, "WORKSPACE_SESSION_EXPIRED")
	case errors.Is(err, ErrDenied):
		gatewayError(w, http.StatusForbidden, "WORKSPACE_ACCESS_DENIED")
	case errors.Is(err, ErrNotReady):
		gatewayError(w, http.StatusConflict, "WORKSPACE_CONNECTION_NOT_READY")
	default:
		gatewayError(w, http.StatusServiceUnavailable, "WORKSPACE_GATEWAY_UNAVAILABLE")
	}
}
