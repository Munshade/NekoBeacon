package main

import "testing"

func TestValidateLocalSettingsURL(t *testing.T) {
	if err := validateLocalSettingsURL("http://127.0.0.1:54321/auth?t=abc123"); err != nil {
		t.Fatalf("expected valid loopback settings URL, got %v", err)
	}
	for _, bad := range []string{
		"https://127.0.0.1:54321/auth?t=abc",
		"http://127.0.0.1.evil.example:80/auth?t=abc",
		"http://localhost:54321/auth?t=abc",
		"file:///C:/Windows/System32/calc.exe",
		"http://127.0.0.1/no-port",
		"",
	} {
		if err := validateLocalSettingsURL(bad); err == nil {
			t.Fatalf("expected validateLocalSettingsURL(%q) to fail", bad)
		}
	}
}
