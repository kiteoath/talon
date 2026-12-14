package node

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"talon/internal/config"
	"talon/internal/protocol"
)

func newTLSWSServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		for {
			if _, _, err := ws.ReadMessage(); err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	u := "wss" + strings.TrimPrefix(srv.URL, "https")
	return srv, u
}

func fingerprint(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.Raw)
	parts := make([]string, len(sum))
	for i, b := range sum {
		parts[i] = fmt.Sprintf("%02X", b)
	}
	return "sha256:" + strings.Join(parts, ":")
}

func TestNewDialerTLSModes(t *testing.T) {
	strict, err := NewDialer(DialOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if strict.TLSClientConfig == nil || strict.TLSClientConfig.InsecureSkipVerify || strict.TLSClientConfig.VerifyPeerCertificate != nil {
		t.Fatalf("strict TLS config = %+v", strict.TLSClientConfig)
	}
	insecure, err := NewDialer(DialOptions{TLSMode: config.TLSModeInsecure})
	if err != nil {
		t.Fatal(err)
	}
	if insecure.TLSClientConfig == nil || !insecure.TLSClientConfig.InsecureSkipVerify || insecure.TLSClientConfig.VerifyPeerCertificate != nil {
		t.Fatalf("insecure TLS config = %+v", insecure.TLSClientConfig)
	}
	pin := "sha256:" + strings.Repeat("ab", 32)
	pinned, err := NewDialer(DialOptions{TLSMode: config.TLSModePin, TLSPin: pin})
	if err != nil {
		t.Fatal(err)
	}
	if pinned.TLSClientConfig == nil || !pinned.TLSClientConfig.InsecureSkipVerify || pinned.TLSClientConfig.VerifyPeerCertificate == nil {
		t.Fatalf("pin TLS config = %+v", pinned.TLSClientConfig)
	}
}

func TestNewDialerPinModeRequiresPin(t *testing.T) {
	if _, err := NewDialer(DialOptions{TLSMode: config.TLSModePin, TLSPin: ""}); err == nil || !strings.Contains(err.Error(), "tls_pin") {
		t.Fatalf("pin mode without pin error = %v", err)
	}
	if _, err := NewDialer(DialOptions{TLSMode: config.TLSModePin, TLSPin: "sha256:bad"}); err == nil {
		t.Fatal("pin mode with malformed pin accepted")
	}
}

func TestDialWithPinSelfSignedCertificate(t *testing.T) {
	srv, wsURL := newTLSWSServer(t)
	goodPin := fingerprint(srv.Certificate())

	cases := []struct {
		name    string
		pin     string
		wantOK  bool
		wantErr string
	}{
		{
			name:   "canonical pin succeeds",
			pin:    goodPin,
			wantOK: true,
		},
		{
			name:   "lowercase without colons succeeds",
			pin:    strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(goodPin, "sha256:"), ":", "")),
			wantOK: true,
		},
		{
			name:    "wrong pin fails",
			pin:     "sha256:" + strings.Repeat("00", 32),
			wantOK:  false,
			wantErr: "指纹",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, err := NewDialer(DialOptions{TLSMode: config.TLSModePin, TLSPin: tc.pin})
			if err != nil {
				t.Fatalf("NewDialer: %v", err)
			}
			ws, _, err := d.Dial(wsURL, nil)
			if tc.wantOK {
				if err != nil {
					t.Fatalf("dial with correct pin failed: %v", err)
				}
				_ = ws.Close()
				return
			}
			if err == nil {
				_ = ws.Close()
				t.Fatalf("dial with wrong pin succeeded")
			}
			if tc.wantErr != "" && !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("wrong pin error = %v, want it to mention %q", err, tc.wantErr)
			}
			if strings.Contains(err.Error(), strings.TrimPrefix(tc.pin, "sha256:")) {
				t.Fatalf("tls_pin leaked into dial error: %v", err)
			}
		})
	}

	// Strict mode must reject the same self-signed server.
	strict, err := NewDialer(DialOptions{TLSMode: config.TLSModeStrict})
	if err != nil {
		t.Fatal(err)
	}
	if ws, _, err := strict.Dial(wsURL, nil); err == nil {
		_ = ws.Close()
		t.Fatal("strict mode accepted a self-signed certificate")
	}
}

func TestNewDialerHTTPProxy(t *testing.T) {
	srv, wsURL := newTLSWSServer(t)
	_ = srv

	var hits int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		if r.Method != http.MethodConnect {
			http.Error(w, "CONNECT required", http.StatusMethodNotAllowed)
			return
		}
		dest, err := net.DialTimeout("tcp", r.Host, 3*time.Second)
		if err != nil {
			http.Error(w, "dial target failed", http.StatusBadGateway)
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			_ = dest.Close()
			http.Error(w, "hijack unsupported", http.StatusInternalServerError)
			return
		}
		conn, _, err := hj.Hijack()
		if err != nil {
			_ = dest.Close()
			return
		}
		_, _ = conn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
		go func() {
			_, _ = io.Copy(dest, conn)
			_ = dest.Close()
		}()
		go func() {
			_, _ = io.Copy(conn, dest)
			_ = conn.Close()
		}()
	}))
	defer proxySrv.Close()
	proxyURL := "http://" + strings.TrimPrefix(proxySrv.URL, "http://")

	d, err := NewDialer(DialOptions{Proxy: proxyURL, TLSMode: config.TLSModeInsecure})
	if err != nil {
		t.Fatalf("NewDialer: %v", err)
	}
	if d.Proxy == nil {
		t.Fatal("http proxy did not set Dialer.Proxy")
	}
	ws, _, err := d.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial through http proxy failed: %v", err)
	}
	_ = ws.Close()
	if atomic.LoadInt32(&hits) == 0 {
		t.Fatal("proxy was not contacted")
	}
}

func TestNewDialerSocks5Proxy(t *testing.T) {
	_, wsURL := newTLSWSServer(t)

	var hits int32
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				atomic.AddInt32(&hits, 1)
				if err := serveSOCKS5(c); err != nil {
					return
				}
			}(conn)
		}
	}()

	d, err := NewDialer(DialOptions{Proxy: "socks5://" + ln.Addr().String(), TLSMode: config.TLSModeInsecure})
	if err != nil {
		t.Fatalf("NewDialer: %v", err)
	}
	if d.NetDialContext == nil {
		t.Fatal("socks5 proxy did not install NetDialContext")
	}
	ws, _, err := d.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial through socks5 proxy failed: %v", err)
	}
	_ = ws.Close()
	if atomic.LoadInt32(&hits) == 0 {
		t.Fatal("socks5 proxy was not contacted")
	}
}

// serveSOCKS5 implements just enough of RFC 1928 (no-auth CONNECT) for the
// dialer test. It handles one connection.
func serveSOCKS5(c net.Conn) error {
	var hdr [2]byte
	if _, err := io.ReadFull(c, hdr[:]); err != nil {
		return err
	}
	if hdr[0] != 5 {
		return fmt.Errorf("socks version %d", hdr[0])
	}
	methods := make([]byte, int(hdr[1]))
	if _, err := io.ReadFull(c, methods); err != nil {
		return err
	}
	if _, err := c.Write([]byte{5, 0}); err != nil {
		return err
	}
	var req [4]byte
	if _, err := io.ReadFull(c, req[:]); err != nil {
		return err
	}
	if req[0] != 5 || req[1] != 1 {
		return fmt.Errorf("unsupported socks request")
	}
	var host string
	switch req[3] {
	case 1:
		var ip [4]byte
		if _, err := io.ReadFull(c, ip[:]); err != nil {
			return err
		}
		host = net.IP(ip[:]).String()
	case 3:
		var l [1]byte
		if _, err := io.ReadFull(c, l[:]); err != nil {
			return err
		}
		name := make([]byte, int(l[0]))
		if _, err := io.ReadFull(c, name); err != nil {
			return err
		}
		host = string(name)
	case 4:
		var ip [16]byte
		if _, err := io.ReadFull(c, ip[:]); err != nil {
			return err
		}
		host = net.IP(ip[:]).String()
	default:
		return fmt.Errorf("unsupported socks atyp %d", req[3])
	}
	var port [2]byte
	if _, err := io.ReadFull(c, port[:]); err != nil {
		return err
	}
	dest, err := net.DialTimeout("tcp", net.JoinHostPort(host, fmt.Sprint(binary.BigEndian.Uint16(port[:]))), 3*time.Second)
	if err != nil {
		_, _ = c.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0})
		return err
	}
	defer dest.Close()
	if _, err := c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}); err != nil {
		return err
	}
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(dest, c)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(c, dest)
		done <- struct{}{}
	}()
	<-done
	return nil
}

func TestNewDialerSystemProxyUsesEnvironment(t *testing.T) {
	for _, key := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		t.Setenv(key, "")
	}
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:7897")
	d, err := NewDialer(DialOptions{Proxy: config.HubProxySystem})
	if err != nil {
		t.Fatal(err)
	}
	if d.Proxy == nil {
		t.Fatal("system proxy did not resolve HTTPS_PROXY")
	}
	req, _ := http.NewRequest(http.MethodGet, "http://example.test/", nil)
	u, err := d.Proxy(req)
	if err != nil || u == nil || u.Host != "127.0.0.1:7897" {
		t.Fatalf("resolved proxy = %v, %v", u, err)
	}

	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("HTTP_PROXY", "socks5://127.0.0.1:1080")
	d, err = NewDialer(DialOptions{Proxy: config.HubProxySystem})
	if err != nil {
		t.Fatal(err)
	}
	if d.NetDialContext == nil {
		t.Fatal("system proxy HTTP_PROXY=socks5:// was not used")
	}

	for _, key := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		t.Setenv(key, "")
	}
	d, err = NewDialer(DialOptions{Proxy: config.HubProxySystem})
	if err != nil {
		t.Fatal(err)
	}
	if d.Proxy != nil || d.NetDialContext != nil {
		t.Fatal("empty system proxy environment should mean direct")
	}
}

func TestNewDialerRejectsInvalidProxyWithoutLeakingCredentials(t *testing.T) {
	for _, raw := range []string{
		"ftp://user:pw@127.0.0.1:21",
		"http://",
	} {
		_, err := NewDialer(DialOptions{Proxy: raw})
		if err == nil {
			t.Fatalf("invalid proxy %q accepted", raw)
		}
		if strings.Contains(err.Error(), "pw@") || strings.Contains(err.Error(), "user:") {
			t.Fatalf("proxy credentials leaked in error: %v", err)
		}
	}
	if _, err := NewDialer(DialOptions{Proxy: "socks5://user:pw@127.0.0.1:1080"}); err != nil {
		t.Fatalf("valid socks5 proxy with credentials rejected: %v", err)
	}
}

func TestRunAutoReconnectFalseReturnsOnFirstFailure(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	type result struct {
		err     error
		elapsed time.Duration
	}
	done := make(chan result, 1)
	start := time.Now()
	go func() {
		err := Run(ctx, Config{
			HubURL:        "ws://" + addr + "/hub",
			Token:         "tln_x",
			Name:          "n",
			AutoReconnect: false,
		})
		done <- result{err: err, elapsed: time.Since(start)}
	}()
	select {
	case r := <-done:
		if r.err == nil {
			t.Fatal("Run returned nil, want the dial error")
		}
		if r.elapsed > 3*time.Second {
			t.Fatalf("Run took %s; auto_reconnect=false should return promptly", r.elapsed)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("Run kept retrying after the first failure with auto_reconnect=false")
	}
}

func TestRunAutoReconnectTrueKeepsRetryingUntilCancelled(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Config{
			HubURL:        "ws://" + addr + "/hub",
			Token:         "tln_x",
			Name:          "n",
			AutoReconnect: true,
		})
	}()
	select {
	case err := <-done:
		t.Fatalf("Run returned early with auto_reconnect=true: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run after cancel = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop after context cancellation")
	}
}

func TestRunRejectsPinModeWithoutPinBeforeDialing(t *testing.T) {
	err := Run(context.Background(), Config{
		HubURL:        "ws://127.0.0.1:1/hub",
		Token:         "tln_x",
		Name:          "n",
		TLSMode:       config.TLSModePin,
		TLSPin:        "",
		AutoReconnect: true,
	})
	if err == nil || !strings.Contains(err.Error(), "tls_pin") {
		t.Fatalf("Run error = %v", err)
	}
}

// Compile-time check that protocol stays at the documented version.
func TestProtocolVersionUnchanged(t *testing.T) {
	if protocol.Protocol != 1 {
		t.Fatalf("protocol version changed: %d", protocol.Protocol)
	}
}
