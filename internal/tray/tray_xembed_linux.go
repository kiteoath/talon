//go:build linux

// XEmbed system-tray backend (freedesktop System Tray Protocol).
//
// Xfce — and any panel that only implements the legacy tray — renders icons
// docked through this protocol. Talon creates a small window, asks the tray
// manager selected by _NET_SYSTEM_TRAY_S<screen> to dock it, and paints the
// state icon into it. Left-clicking the icon opens the settings window.
//
// Pure Go: speaks X11 through github.com/jezek/xgb, no cgo.
package tray

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/png"
	"log"
	"os"
	"sync"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
)

var (
	xembedMu       sync.Mutex
	xembedInstance *xembedTray
	xembedQuit     bool
)

// xembedTray is one docked icon window.
type xembedTray struct {
	conn   *xgb.Conn
	setup  *xproto.SetupInfo
	screen *xproto.ScreenInfo
	win    xproto.Window
	gc     xproto.Gcontext
	opcode xproto.Atom
	snap   func() View
}

// runXEmbed blocks on the X11 event loop until stopXEmbed is called. It never
// panics and never exits the process: a missing tray manager or display simply
// leaves the business loop running without an icon.
func runXEmbed(opts Options) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("talon tray(xembed): recovered from panic: %v", r)
		}
	}()
	if opts.Snapshot == nil {
		return
	}
	if os.Getenv("DISPLAY") == "" {
		log.Printf("talon tray: no DISPLAY; continuing without a tray icon")
		return
	}
	conn, err := xgb.NewConn()
	if err != nil {
		log.Printf("talon tray(xembed): connect to X failed: %v", err)
		return
	}
	t := &xembedTray{conn: conn, snap: opts.Snapshot}
	if err := t.dock(); err != nil {
		log.Printf("talon tray(xembed): %v", err)
		conn.Close()
		return
	}
	log.Printf("talon tray(xembed): docked window 0x%x (waiting for expose)", t.win)

	xembedMu.Lock()
	xembedInstance = t
	asked := xembedQuit
	xembedMu.Unlock()
	if asked {
		conn.Close()
		return
	}

	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(2 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				t.paint()
			}
		}
	}()

	t.loop(opts)
	close(stop)
	<-done
	conn.Close()

	xembedMu.Lock()
	xembedInstance = nil
	xembedMu.Unlock()
}

// stopXEmbed closes the X connection, which ends the event loop.
func stopXEmbed() {
	xembedMu.Lock()
	xembedQuit = true
	inst := xembedInstance
	xembedMu.Unlock()
	if inst != nil && inst.conn != nil {
		inst.conn.Close()
	}
}

func (t *xembedTray) atom(name string) xproto.Atom {
	r, err := xproto.InternAtom(t.conn, false, uint16(len(name)), name).Reply()
	if err != nil || r == nil {
		return 0
	}
	return r.Atom
}

// dock creates the window and asks the tray manager to embed it.
func (t *xembedTray) dock() error {
	t.setup = xproto.Setup(t.conn)
	if t.setup == nil || len(t.setup.Roots) == 0 {
		return errors.New("X server reported no screens")
	}
	t.screen = t.setup.DefaultScreen(t.conn)

	t.opcode = t.atom("_NET_SYSTEM_TRAY_OPCODE")
	if t.opcode == 0 {
		return errors.New("cannot intern _NET_SYSTEM_TRAY_OPCODE")
	}
	selection := t.atom(fmt.Sprintf("_NET_SYSTEM_TRAY_S%d", 0))
	if selection == 0 {
		return errors.New("cannot intern _NET_SYSTEM_TRAY_S selection")
	}
	owner, err := xproto.GetSelectionOwner(t.conn, selection).Reply()
	if err != nil {
		return fmt.Errorf("query tray selection: %w", err)
	}
	if owner == nil || owner.Owner == 0 {
		return errors.New("no system tray manager (panel has no tray plugin loaded)")
	}

	wid, err := xproto.NewWindowId(t.conn)
	if err != nil {
		return err
	}
	const size = 16
	// All X requests here are fire-and-forget: Check() forces conn.Sync(), which
	// reads the socket and deadlocks against the event loop. X11 requests are
	// ordered, so a later Reply() (GetSelectionOwner) would surface any failure.
	xproto.CreateWindow(t.conn, t.screen.RootDepth, wid, t.screen.Root,
		0, 0, size, size, 0, xproto.WindowClassInputOutput, t.screen.RootVisual,
		xproto.CwBackPixel|xproto.CwEventMask,
		[]uint32{0, xproto.EventMaskExposure | xproto.EventMaskButtonPress | xproto.EventMaskStructureNotify})
	gid, err := xproto.NewGcontextId(t.conn)
	if err != nil {
		return err
	}
	xproto.CreateGC(t.conn, gid, xproto.Drawable(wid), 0, nil)
	t.win, t.gc = wid, gid

	// XEmbed requires every client window to carry _XEMBED_INFO (version 0,
	// flags with XEMBED_MAPPED). Without it the panel keeps the socket at its
	// off-screen placeholder (-9999) instead of laying the icon out.
	if infoAtom := t.atom("_XEMBED_INFO"); infoAtom != 0 {
		info := make([]byte, 8)
		binary.LittleEndian.PutUint32(info[0:4], 0) // version
		binary.LittleEndian.PutUint32(info[4:8], 1) // XEMBED_MAPPED
		xproto.ChangeProperty(t.conn, xproto.PropModeReplace, wid, infoAtom,
			xproto.AtomCardinal, 32, 2, info)
	}

	// SYSTEM_TRAY_REQUEST_DOCK: type=_NET_SYSTEM_TRAY_OPCODE, data[1]=0, data[2]=window
	msg := xproto.ClientMessageEvent{
		Format: 32,
		Window: owner.Owner,
		Type:   t.opcode,
		Data:   xproto.ClientMessageDataUnionData32New([]uint32{0, 0, uint32(wid), 0, 0}),
	}
	// Map before docking: the panel reparents an already-mapped window and lets
	// GTK lay the socket out. Leaving it unmapped means no Expose ever arrives,
	// so the icon is drawn nowhere and the panel shows an empty socket.
	xproto.MapWindow(t.conn, wid)

	xproto.SendEvent(t.conn, false, owner.Owner, xproto.EventMaskNoEvent, string(msg.Bytes()))
	return nil
}

// paint renders the current state icon into the docked window.
func (t *xembedTray) paint() {
	if t.win == 0 || t.snap == nil {
		return
	}
	src, err := png.Decode(bytes.NewReader(iconPNG(t.snap().Icon())))
	if err != nil {
		log.Printf("talon tray(xembed): decode icon: %v", err)
		return
	}
	const size = 16
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	sb := src.Bounds()
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			img.Set(x, y, src.At(sb.Min.X+x*sb.Dx()/size, sb.Min.Y+y*sb.Dy()/size))
		}
	}
	// X11 ZPixmap on depth 24/32 is 4 bytes per pixel, little-endian BGRX.
	buf := make([]byte, size*size*4)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			r, g, b, _ := img.At(x, y).RGBA()
			i := (y*size + x) * 4
			buf[i+0] = byte(b >> 8)
			buf[i+1] = byte(g >> 8)
			buf[i+2] = byte(r >> 8)
			buf[i+3] = 0
		}
	}
	// PutImage is fire-and-forget on purpose: Check()/Reply() read the X socket,
	// and WaitForEvent is the only reader during the event loop. Blocking here
	// would deadlock the whole process (and the node with it).
	xproto.PutImage(t.conn, xproto.ImageFormatZPixmap, xproto.Drawable(t.win), t.gc,
		size, size, 0, 0, 0, t.screen.RootDepth, buf)
}

// loop serves expose/click events. It returns when the connection closes.
func (t *xembedTray) loop(opts Options) {
	for {
		ev, err := t.conn.WaitForEvent()
		if err != nil {
			return
		}
		switch e := ev.(type) {
		case xproto.ExposeEvent:
			if e.Window == t.win && e.Count == 0 {
				t.paint()
			}
		case xproto.ConfigureNotifyEvent:
			if e.Window == t.win {
				t.paint()
			}
		case xproto.ButtonPressEvent:
			if e.Event == t.win && opts.Actions.OnOpenConfig != nil {
				go func() {
					if err := opts.Actions.OnOpenConfig(); err != nil {
						log.Printf("talon tray(xembed): open config: %v", err)
					}
				}()
			}
		}
	}
}
