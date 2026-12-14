//go:build linux

package executor

import (
	"errors"
	"os"
	"strings"
	"sync"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
)

// errDesktopUnavailable is the contract's terminal error when the node has no
// usable X11 desktop. The text is emitted verbatim in the executor's
// {"error":"..."} envelope, so it must not gain detail. The underlying reason is
// intentionally not wrapped into the returned error (it is only used for the
// boolean Caps probe); operators see it through doctor and the node log.
var errDesktopUnavailable = errors.New("DESKTOP_UNAVAILABLE")

// x11Session owns one connection for exactly one capability invocation. Input
// actions and snapshots are short-lived; opening a fresh connection per action
// also means a dead X server is detected before every action, as required.
type x11Session struct {
	conn   *xgb.Conn
	setup  *xproto.SetupInfo
	screen xproto.ScreenInfo
	root   xproto.Window
	width  int
	height int
}

func (s *x11Session) Close() {
	if s != nil && s.conn != nil {
		s.conn.Close()
	}
}

// x11Display resolves the display according to the task contract:
//
//  1. DISPLAY when set and non-empty;
//  2. otherwise the lowest-numbered /tmp/.X11-unix/X* socket (X0 -> ":0").
//
// An empty result means there is no X11 endpoint to try; callers must degrade
// instead of panicking.
func x11Display() string {
	if d := strings.TrimSpace(os.Getenv("DISPLAY")); d != "" {
		return d
	}
	return x11DisplayFromSockets("/tmp/.X11-unix")
}

// x11DisplayFromSockets reads the socket directory and delegates the selection
// rule to chooseX11Display, which is unit-tested platform-independently.
func x11DisplayFromSockets(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return chooseX11Display("", nil)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return chooseX11Display("", names)
}

var xauthOnce sync.Once

// ensureXAuthority makes the resolved authority file visible to jezek/xgb,
// which reads XAUTHORITY (or $HOME/.Xauthority) during its handshake. The task
// also allows /tmp/.Xauthority, which xgb does not know about. Setting the
// variable once is idempotent and harmless to child shells; not doing it would
// make the documented /tmp fallback unusable.
func ensureXAuthority() {
	xauthOnce.Do(func() {
		path := resolveXAuthority()
		if path == "" {
			return
		}
		if current := strings.TrimSpace(os.Getenv("XAUTHORITY")); current == path {
			return
		}
		_ = os.Setenv("XAUTHORITY", path)
	})
}

// resolveXAuthority implements the documented order: $XAUTHORITY, then
// $HOME/.Xauthority, then /tmp/.Xauthority. Only existing files are accepted.
func resolveXAuthority() string {
	return chooseXAuthority(
		os.Getenv("XAUTHORITY"),
		os.Getenv("HOME"),
		"/tmp/.Xauthority",
		fileExists,
	)
}

func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

// openX11 connects and completes the X setup handshake. Any failure is
// reported as DESKTOP_UNAVAILABLE: there is no usable desktop, regardless of
// whether DISPLAY was empty, stale, or pointed at a rejecting server.
func openX11() (*x11Session, error) {
	display := x11Display()
	if display == "" {
		return nil, errDesktopUnavailable
	}
	ensureXAuthority()
	conn, err := xgb.NewConnDisplay(display)
	if err != nil {
		return nil, errDesktopUnavailable
	}
	setup := xproto.Setup(conn)
	if setup == nil || conn.DefaultScreen < 0 || conn.DefaultScreen >= len(setup.Roots) {
		conn.Close()
		return nil, errDesktopUnavailable
	}
	screen := setup.Roots[conn.DefaultScreen]
	geom, err := xproto.GetGeometry(conn, xproto.Drawable(screen.Root)).Reply()
	if err != nil || geom.Width == 0 || geom.Height == 0 {
		conn.Close()
		return nil, errDesktopUnavailable
	}
	return &x11Session{
		conn:   conn,
		setup:  setup,
		screen: screen,
		root:   screen.Root,
		width:  int(geom.Width),
		height: int(geom.Height),
	}, nil
}

// linuxDesktopAvailable is the platform probe used by Caps. A successful
// connect plus setup handshake means screen.snapshot and computer.act can be
// advertised; a server that accepts the socket but fails GetSetup must not be
// advertised.
func linuxDesktopAvailable() bool {
	s, err := openX11()
	if err != nil {
		return false
	}
	s.Close()
	return true
}

// x11RootVisual finds the visual that describes the root window's pixel
// layout. It falls back to the conventional 24-bit TrueColor masks when the
// server omits the root visual (some very old or synthetic servers do).
func x11RootVisual(session *x11Session, depth byte) (xproto.VisualInfo, bool) {
	for _, d := range session.screen.AllowedDepths {
		if d.Depth != depth {
			continue
		}
		for _, v := range d.Visuals {
			if v.VisualId == session.screen.RootVisual {
				return v, true
			}
		}
	}
	if depth == 24 || depth == 32 {
		return xproto.VisualInfo{
			VisualId:  session.screen.RootVisual,
			RedMask:   0x00ff0000,
			GreenMask: 0x0000ff00,
			BlueMask:  0x000000ff,
		}, true
	}
	return xproto.VisualInfo{}, false
}

// x11PixmapFormat returns the pixmap format for depth, including its bits per
// pixel and scanline padding.
func x11PixmapFormat(session *x11Session, depth byte) (xproto.Format, bool) {
	for _, f := range session.setup.PixmapFormats {
		if f.Depth == depth {
			return f, true
		}
	}
	return xproto.Format{}, false
}
