//go:build windows

package main

import (
	"strings"
	"testing"
	"time"
)

func TestInstanceObjectNames(t *testing.T) {
	a := instanceObjectNames(`C:\Data\Talon`, "node")
	b := instanceObjectNames(`c:\data\talon\`, "node")
	if a != b {
		t.Fatalf("names should normalize case and trailing slash: %+v vs %+v", a, b)
	}
	if !strings.HasPrefix(a.mutex, `Global\TalonUI`) || !strings.HasPrefix(a.event, `Global\TalonUI`) {
		t.Fatalf("names lost the Global\\TalonUI prefix: %+v", a)
	}
	if a.mutex == a.event {
		t.Fatalf("mutex and event must differ: %+v", a)
	}
	hub := instanceObjectNames(`C:\Data\Talon`, "hub")
	if hub.mutex == a.mutex {
		t.Fatalf("node and hub must not share a mutex: %+v", hub)
	}
}

func TestSingleInstanceActivatesFirst(t *testing.T) {
	dir := t.TempDir()

	first, already, err := acquireSingleInstance(dir, "node")
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	if already {
		t.Fatal("first instance reported already running")
	}
	defer first.release()

	activated := make(chan struct{}, 1)
	go first.watch(func() { activated <- struct{}{} })

	second, already, err := acquireSingleInstance(dir, "node")
	if err != nil {
		t.Fatalf("second acquire: %v", err)
	}
	if !already {
		second.release()
		t.Fatal("second instance did not detect the first")
	}
	defer second.release()

	if err := second.signal(); err != nil {
		t.Fatalf("signal: %v", err)
	}
	select {
	case <-activated:
	case <-time.After(5 * time.Second):
		t.Fatal("first instance was not activated")
	}
}

func TestSingleInstanceSeparateRoles(t *testing.T) {
	dir := t.TempDir()

	node, already, err := acquireSingleInstance(dir, "node")
	if err != nil || already {
		t.Fatalf("node acquire: already=%v err=%v", already, err)
	}
	defer node.release()

	hub, already, err := acquireSingleInstance(dir, "hub")
	if err != nil {
		t.Fatalf("hub acquire: %v", err)
	}
	if already {
		t.Fatal("hub was blocked by the node instance")
	}
	hub.release()
}
