package proxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/crossgg/cloud-vm-manager/internal/config"
	"github.com/crossgg/cloud-vm-manager/internal/netguard"
	xproxy "golang.org/x/net/proxy"
)

type ProxyRouter struct {
	proxies  map[string]config.ProxyConfig
	bindings map[string]config.ProxyBinding
}

func NewProxyRouter(proxies []config.ProxyConfig, bindings []config.ProxyBinding) *ProxyRouter {
	router := &ProxyRouter{
		proxies:  make(map[string]config.ProxyConfig, len(proxies)),
		bindings: make(map[string]config.ProxyBinding, len(bindings)),
	}
	for _, p := range proxies {
		router.proxies[p.ID] = p
	}
	for _, b := range bindings {
		router.bindings[config.ProxyBindingKey(b.Provider, b.Account)] = b
	}
	return router
}

func (r *ProxyRouter) HasBinding(provider, account string) bool {
	if r == nil {
		return false
	}
	_, ok := r.bindings[config.ProxyBindingKey(provider, account)]
	return ok
}

func (r *ProxyRouter) AccountProxyID(provider, account string) string {
	if r == nil {
		return ""
	}
	b, ok := r.bindings[config.ProxyBindingKey(provider, account)]
	if !ok {
		return ""
	}
	return strings.TrimSpace(b.ProxyID)
}

func (r *ProxyRouter) DialContext(ctx context.Context, network, targetAddr, proxyID string, allowPrivateTarget bool) (net.Conn, error) {
	if err := validateDialTarget(targetAddr, allowPrivateTarget); err != nil {
		return nil, err
	}
	proxyID = strings.TrimSpace(proxyID)
	if r == nil || proxyID == "" || strings.EqualFold(proxyID, config.ProxyFallbackNone) || strings.EqualFold(proxyID, config.ProxyFallbackDirect) {
		return netguard.Dialer(15*time.Second, allowPrivateTarget).DialContext(ctx, network, targetAddr)
	}
	p, ok := r.proxies[proxyID]
	if !ok {
		return nil, fmt.Errorf("proxy %q not found", proxyID)
	}
	return DialThroughProxy(ctx, network, targetAddr, p.URL)
}

func validateDialTarget(targetAddr string, allowPrivate bool) error {
	host, _, err := net.SplitHostPort(targetAddr)
	if err != nil {
		return fmt.Errorf("invalid target address %q", targetAddr)
	}
	host = strings.TrimSpace(strings.Trim(host, "[]"))
	if host == "" {
		return fmt.Errorf("empty target host")
	}
	if ip := net.ParseIP(host); ip != nil {
		return netguard.ValidateIP(ip, allowPrivate)
	}
	lower := strings.ToLower(host)
	if !allowPrivate && (lower == "localhost" || strings.HasSuffix(lower, ".localhost") || lower == "metadata.google.internal") {
		return fmt.Errorf("blocked local/metadata hostname %q", host)
	}
	return nil
}

func DialThroughProxy(ctx context.Context, network, targetAddr, rawProxyURL string) (net.Conn, error) {
	normalized, err := config.NormalizeProxyURL(rawProxyURL)
	if err != nil {
		return nil, err
	}
	parsed, err := url.Parse(normalized)
	if err != nil {
		return nil, err
	}
	proxyDialer := netguard.Dialer(15*time.Second, netguard.AllowPrivateProxy())

	switch parsed.Scheme {
	case "socks5", "socks5h":
		var auth *xproxy.Auth
		if parsed.User != nil {
			pw, _ := parsed.User.Password()
			auth = &xproxy.Auth{User: parsed.User.Username(), Password: pw}
		}
		d, err := xproxy.SOCKS5("tcp", parsed.Host, auth, proxyDialer)
		if err != nil {
			return nil, fmt.Errorf("create SOCKS5 dialer: %w", err)
		}
		if cd, ok := d.(xproxy.ContextDialer); ok {
			return cd.DialContext(ctx, network, targetAddr)
		}
		return d.Dial(network, targetAddr)

	case "http", "https":
		conn, err := proxyDialer.DialContext(ctx, "tcp", parsed.Host)
		if err != nil {
			return nil, fmt.Errorf("dial HTTP proxy %s: %w", parsed.Host, err)
		}
		if parsed.Scheme == "https" {
			tlsConn := tls.Client(conn, &tls.Config{ServerName: parsed.Hostname()})
			if err := tlsConn.HandshakeContext(ctx); err != nil {
				_ = conn.Close()
				return nil, fmt.Errorf("TLS handshake with proxy %s: %w", parsed.Host, err)
			}
			conn = tlsConn
		}
		if deadline, ok := ctx.Deadline(); ok {
			_ = conn.SetDeadline(deadline)
		} else {
			_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
		}
		var sb strings.Builder
		sb.WriteString("CONNECT " + targetAddr + " HTTP/1.1\r\n")
		sb.WriteString("Host: " + targetAddr + "\r\n")
		if parsed.User != nil {
			pw, _ := parsed.User.Password()
			cred := base64.StdEncoding.EncodeToString([]byte(parsed.User.Username() + ":" + pw))
			sb.WriteString("Proxy-Authorization: Basic " + cred + "\r\n")
		}
		sb.WriteString("\r\n")
		if _, err := io.WriteString(conn, sb.String()); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("send CONNECT to proxy: %w", err)
		}
		br := bufio.NewReader(conn)
		resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
		if err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("read proxy CONNECT response: %w", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			_ = conn.Close()
			return nil, fmt.Errorf("proxy CONNECT rejected: %s", resp.Status)
		}
		_ = conn.SetDeadline(time.Time{})
		if br.Buffered() > 0 {
			return &bufferedConn{Conn: conn, br: br}, nil
		}
		return conn, nil
	default:
		return nil, fmt.Errorf("unsupported proxy scheme %q", parsed.Scheme)
	}
}

type bufferedConn struct {
	net.Conn
	br *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) {
	return c.br.Read(p)
}

func (r *ProxyRouter) HTTPClient(provider, account string, timeout time.Duration) (*http.Client, error) {
	if r == nil {
		return &http.Client{Timeout: timeout}, nil
	}
	binding, ok := r.bindings[config.ProxyBindingKey(provider, account)]
	if !ok {
		return &http.Client{Timeout: timeout}, nil
	}
	return r.HTTPClientByID(binding.ProxyID, binding.FallbackProxyID, timeout)
}

// HTTPClientByID builds an HTTP client routed through the specified proxy ID and optional fallback policy.
func (r *ProxyRouter) HTTPClientByID(proxyID, fallbackProxyID string, timeout time.Duration) (*http.Client, error) {
	proxyID = strings.TrimSpace(proxyID)
	if r == nil || proxyID == "" || strings.EqualFold(proxyID, config.ProxyFallbackNone) || strings.EqualFold(proxyID, config.ProxyFallbackDirect) {
		return &http.Client{Timeout: timeout, Transport: DirectTransport()}, nil
	}
	primary, ok := r.proxies[proxyID]
	if !ok {
		return nil, fmt.Errorf("primary proxy %q not found", proxyID)
	}
	primaryTransport, err := TransportForProxy(primary.URL)
	if err != nil {
		return nil, err
	}
	fallbackID := config.NormalizeProxyFallback(fallbackProxyID)
	if fallbackID == config.ProxyFallbackNone {
		return &http.Client{Timeout: timeout, Transport: primaryTransport}, nil
	}

	var fallback http.RoundTripper
	if fallbackID == config.ProxyFallbackDirect {
		fallback = DirectTransport()
	} else {
		fallbackProxy, ok := r.proxies[fallbackID]
		if !ok {
			return nil, fmt.Errorf("fallback proxy %q not found", fallbackID)
		}
		fallback, err = TransportForProxy(fallbackProxy.URL)
		if err != nil {
			return nil, err
		}
	}
	return &http.Client{
		Timeout: timeout,
		Transport: &fallbackRoundTripper{
			primary:  primaryTransport,
			fallback: fallback,
		},
	}, nil
}

func TransportForProxy(raw string) (http.RoundTripper, error) {
	normalized, err := config.NormalizeProxyURL(raw)
	if err != nil {
		return nil, err
	}
	parsed, _ := url.Parse(normalized)
	allowPrivate := netguard.AllowPrivateProxy()
	proxyDialer := netguard.Dialer(15*time.Second, allowPrivate)

	if parsed.Scheme == "http" || parsed.Scheme == "https" {
		transport := DirectTransport()
		transport.DialContext = proxyDialer.DialContext
		transport.Proxy = http.ProxyURL(parsed)
		return transport, nil
	}

	var auth *xproxy.Auth
	if parsed.User != nil {
		password, _ := parsed.User.Password()
		auth = &xproxy.Auth{User: parsed.User.Username(), Password: password}
	}
	dialer, err := xproxy.SOCKS5("tcp", parsed.Host, auth, proxyDialer)
	if err != nil {
		return nil, fmt.Errorf("create SOCKS5 dialer: %w", err)
	}
	transport := DirectTransport()
	transport.Proxy = nil
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if contextDialer, ok := dialer.(xproxy.ContextDialer); ok {
			return contextDialer.DialContext(ctx, network, address)
		}
		return dialer.Dial(network, address)
	}
	return transport, nil
}

func DirectTransport() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.IdleConnTimeout = 15 * time.Second
	return transport
}

type fallbackRoundTripper struct {
	primary  http.RoundTripper
	fallback http.RoundTripper
}

func (t *fallbackRoundTripper) CloseIdleConnections() {
	if c, ok := t.primary.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
	if c, ok := t.fallback.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}

func (t *fallbackRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.primary.RoundTrip(req)
	if err == nil && !isProxyGatewayFailure(resp.StatusCode) {
		return resp, nil
	}
	if resp != nil {
		if resp.Body != nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
	}
	fallbackRequest, cloneErr := cloneRequestForRetry(req)
	if cloneErr != nil {
		if err != nil {
			return nil, err
		}
		return nil, cloneErr
	}
	return t.fallback.RoundTrip(fallbackRequest)
}

func isProxyGatewayFailure(status int) bool {
	return status == http.StatusProxyAuthRequired || status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout
}

func cloneRequestForRetry(req *http.Request) (*http.Request, error) {
	clone := req.Clone(req.Context())
	if req.Body == nil {
		return clone, nil
	}
	if req.GetBody == nil {
		return nil, fmt.Errorf("request body cannot be replayed through fallback proxy")
	}
	body, err := req.GetBody()
	if err != nil {
		return nil, err
	}
	clone.Body = body
	return clone, nil
}
