package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCheckOrigin(t *testing.T) {
	setAllowedOrigins([]string{"https://app.example.com"})
	defer setAllowedOrigins(nil)

	tests := []struct {
		name   string
		origin string
		host   string
		want   bool
	}{
		{"no origin (non-browser)", "", "tunnel:9933", true},
		{"exact allowlist match", "https://app.example.com", "tunnel:9933", true},
		{"same origin as host", "http://tunnel:9933", "tunnel:9933", true},
		{"cross origin rejected", "https://evil.example.com", "tunnel:9933", false},
		{"allowlisted host with wrong scheme rejected", "http://app.example.com", "tunnel:9933", false},
		{"malformed origin rejected", "not a url", "tunnel:9933", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "http://"+tt.host+"/p", nil)
			if tt.origin != "" {
				r.Header.Set("Origin", tt.origin)
			}
			if got := checkOrigin(r); got != tt.want {
				t.Fatalf("checkOrigin(%q, host %q) = %v, want %v", tt.origin, tt.host, got, tt.want)
			}
		})
	}
}

func TestTrustedProxy(t *testing.T) {
	if err := setTrustedProxies([]string{"127.0.0.1", "10.0.0.0/8"}); err != nil {
		t.Fatal(err)
	}
	defer setTrustedProxies(nil)

	tests := []struct {
		remote string
		want   bool
	}{
		{"127.0.0.1:1234", true},
		{"10.1.2.3:443", true},
		{"192.168.1.1:80", false},
		{"127.0.0.1", true},
	}
	for _, tt := range tests {
		if got := isTrustedProxy(tt.remote); got != tt.want {
			t.Fatalf("isTrustedProxy(%q) = %v, want %v", tt.remote, got, tt.want)
		}
	}

	if err := setTrustedProxies([]string{"not-an-ip"}); err == nil {
		t.Fatal("expected invalid trusted proxy to be rejected")
	}
}

func TestTokenEqual(t *testing.T) {
	if !tokenEqual("secret", "secret") {
		t.Fatal("expected equal tokens to match")
	}
	if tokenEqual("secret", "secrez") || tokenEqual("", "secret") {
		t.Fatal("expected mismatched tokens to be rejected")
	}
}
