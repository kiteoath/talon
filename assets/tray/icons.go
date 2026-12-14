// Package trayassets embeds the tray icons shipped next to the binary. The
// .ico files are the source of truth and are not generated at build time.
package trayassets

import _ "embed"

// Connected is the green icon: connected / listening normally.
//
//go:embed connected.ico
var Connected []byte

// Connecting is the yellow icon: reconnecting / starting.
//
//go:embed connecting.ico
var Connecting []byte

// Error is the red icon: authentication rejected / port in use.
//
//go:embed error.ico
var Error []byte

// PNG variants: the Linux StatusNotifierItem protocol carries ARGB pixmaps, so
// the D-Bus backend consumes PNG and converts it internally.
//
//go:embed connected.png
var ConnectedPNG []byte

//go:embed connecting.png
var ConnectingPNG []byte

//go:embed error.png
var ErrorPNG []byte
