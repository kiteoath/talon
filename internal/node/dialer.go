package node

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/net/proxy"

	"talon/internal/config"
)

// DialOptions are the connection options applied when constructing the node's
// WebSocket dialer. They map 1:1 to config.toml's hub_proxy / tls_mode /
// tls_pin.
type DialOptions struct {
	Proxy   string
	TLSMode string
	TLSPin  string
}

// NewDialer builds the WebSocket dialer for one Hub endpoint. It is exported so
// the settings window's "test connection" button exercises the same proxy and
// TLS rules as the node itself.
//
// The returned errors never include the proxy URL (which may contain
// credentials) or the tls_pin value.
func NewDialer(opts DialOptions) (*websocket.Dialer, error) {
	d := &websocket.Dialer{HandshakeTimeout: 10 * time.Second}

	proxyURL, err := resolveHubProxy(opts.Proxy)
	if err != nil {
		return nil, err
	}
	if proxyURL != "" {
		u, err := url.Parse(proxyURL)
		if err != nil || u.Host == "" {
			return nil, errors.New("hub_proxy 无效：需要 http:// 或 socks5:// 地址")
		}
		switch strings.ToLower(u.Scheme) {
		case "http":
			// http.ProxyURL handles plain HTTP proxies (and CONNECT for wss://).
			d.Proxy = http.ProxyURL(u)
		case "socks5":
			// gorilla/websocket only accepts a proxy URL callback; for SOCKS5
			// we dial through golang.org/x/net/proxy ourselves and leave the
			// HTTP proxy hook empty so the target is resolved by the proxy.
			socksDialer, err := proxy.FromURL(u, proxy.Direct)
			if err != nil {
				return nil, errors.New("无法初始化 socks5 代理")
			}
			d.NetDialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
				if cd, ok := socksDialer.(proxy.ContextDialer); ok {
					return cd.DialContext(ctx, network, addr)
				}
				return socksDialer.Dial(network, addr)
			}
		default:
			return nil, errors.New("hub_proxy 只支持 http:// 或 socks5://")
		}
	}

	tlsMode, normalizedPin, err := config.ValidateTLSOptions(opts.TLSMode, opts.TLSPin)
	if err != nil {
		return nil, err
	}
	switch tlsMode {
	case config.TLSModeStrict:
		// System roots + hostname verification (the default).
		d.TLSClientConfig = &tls.Config{InsecureSkipVerify: false}
	case config.TLSModeInsecure:
		d.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	case config.TLSModePin:
		want, err := config.DecodeTLSPin(normalizedPin)
		if err != nil {
			return nil, err
		}
		d.TLSClientConfig = &tls.Config{
			// Pinning replaces CA/hostname validation: self-signed
			// certificates are expected, and the leaf fingerprint is the
			// identity check. The error never includes the configured pin.
			InsecureSkipVerify: true,
			VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
				if len(rawCerts) == 0 {
					return errors.New("TLS 证书链为空")
				}
				sum := sha256.Sum256(rawCerts[0])
				if subtle.ConstantTimeCompare(sum[:], want) != 1 {
					return errors.New("TLS 证书指纹不匹配（tls_pin）")
				}
				return nil
			},
		}
	default:
		return nil, fmt.Errorf("无效的 tls_mode %q", tlsMode)
	}
	return d, nil
}

// resolveHubProxy turns the config value into an explicit proxy URL or "".
// "system" reads HTTPS_PROXY then HTTP_PROXY (uppercase first, then lowercase),
// mirroring executor.resolveEnsureProxy without sharing browser_proxy.
func resolveHubProxy(raw string) (string, error) {
	normalized, err := config.NormalizeHubProxy(raw)
	if err != nil {
		return "", err
	}
	if normalized != config.HubProxySystem {
		return normalized, nil
	}
	for _, key := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		value := strings.TrimSpace(os.Getenv(key))
		if value == "" {
			continue
		}
		proxyURL, err := config.NormalizeHubProxy(value)
		if err != nil {
			return "", fmt.Errorf("系统代理环境变量 %s 的值无效：%v", key, err)
		}
		if proxyURL == config.HubProxySystem {
			continue
		}
		return proxyURL, nil
	}
	return "", nil
}
