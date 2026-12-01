package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// install signs in again on this error, so a removed computer can be added back with the one-liner.
func TestSendTestReportsARefusedToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	if err := sendTestWith(Config{URL: srv.URL}, "pb_m_gone"); !errors.Is(err, errTokenRefused) {
		t.Fatalf("got %v, want errTokenRefused", err)
	}
}
