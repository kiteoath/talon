package main

import "testing"

func TestCloseRequestConfirmed(t *testing.T) {
	for _, result := range []string{"确定关闭", "Yes", "yes", "OK", "Ok"} {
		if !closeRequestConfirmed(result) {
			t.Fatalf("result %q should confirm closing", result)
		}
	}
	for _, result := range []string{"", "取消", "No", "Cancel", "Error"} {
		if closeRequestConfirmed(result) {
			t.Fatalf("result %q must keep the window open", result)
		}
	}
}
