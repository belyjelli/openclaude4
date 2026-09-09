package main

import "testing"

func TestCheckServeExposure(t *testing.T) {
	cases := []struct {
		name     string
		addr     string
		token    string
		insecure bool
		wantErr  bool
	}{
		{"loopback default, no token", defaultGRPCAddr, "", false, false},
		{"localhost, no token", "localhost:50051", "", false, false},
		{"ipv6 loopback, no token", "[::1]:50051", "", false, false},
		{"wildcard, no token", ":50051", "", false, true},
		{"all interfaces, no token", "0.0.0.0:50051", "", false, true},
		{"ipv6 wildcard, no token", "[::]:50051", "", false, true},
		{"routable, no token", "192.168.1.10:50051", "", false, true},
		{"routable with token", "0.0.0.0:50051", "secret", false, false},
		{"routable with override", "0.0.0.0:50051", "", true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkServeExposure(tc.addr, tc.token, tc.insecure)
			if tc.wantErr && err == nil {
				t.Fatalf("addr %q was accepted without authentication", tc.addr)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("addr %q rejected: %v", tc.addr, err)
			}
		})
	}
}

func TestCheckServeExposure_MalformedAddr(t *testing.T) {
	if err := checkServeExposure("not-an-address", "", false); err == nil {
		t.Fatal("expected an error for a malformed listen address")
	}
}
