package main

import "testing"

func TestIsLoopbackHub(t *testing.T) {
	loopback := []string{
		"ws://127.0.0.1:18790/hub",
		"wss://127.0.0.1/hub",
		"http://127.0.0.1:18790/hub",
		"ws://localhost:18790/hub",
		"ws://LOCALHOST:18790/hub",
		"ws://[::1]:18790/hub",
		"http://[::1]/hub",
		"::1",
		"[::1]",
		"127.0.0.1:18790/hub",
	}
	for _, raw := range loopback {
		if !isLoopbackHub(raw) {
			t.Errorf("isLoopbackHub(%q) = false, want true", raw)
		}
	}

	remote := []string{
		"",
		"ws://192.168.1.2:18790/hub",
		"ws://example.com/hub",
		"ws://127.0.0.2:18790/hub",
		"ws://localhost.example.com/hub",
		"ws://[::2]:18790/hub",
		"not a url",
	}
	for _, raw := range remote {
		if isLoopbackHub(raw) {
			t.Errorf("isLoopbackHub(%q) = true, want false", raw)
		}
	}
}
