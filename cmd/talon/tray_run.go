package main

import (
	"log"

	"talon/internal/tray"
)

// runBusinessWithTray starts the real node/hub loop in a goroutine and gives
// the main goroutine to systray.Run. The tray is decorative: if it returns
// immediately (no Explorer, initialization failure) this function keeps
// waiting for the business loop, which only ends on a real shutdown signal or
// an unrecoverable business error. Stop is called after the business loop to
// tear down a healthy tray without skipping business cleanup.
func runBusinessWithTray(business func() error, snapshot func() tray.View, actions tray.Actions) error {
	if tray.Disabled() {
		// Tests and headless deployments must never create an icon or a
		// message loop. Running the business function on this goroutine keeps
		// the blocking behavior identical (signals still cancel it).
		log.Printf("talon tray: TALON_NO_TRAY is set; continuing without a tray icon")
		return business()
	}

	done := make(chan error, 1)
	go func() {
		err := business()
		done <- err
		tray.Stop()
	}()

	tray.Run(tray.Options{Snapshot: snapshot, Actions: actions})
	return <-done
}
