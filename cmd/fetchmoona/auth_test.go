package main

import "testing"

func TestAuthDisabled(t *testing.T) {
	mode := authMode{}
	if mode.Enabled() {
		t.Error("auth should be disabled")
	}
}
