package main

import (
	"fmt"
	"net"
	"strings"
)

// defaultGRPCAddr binds loopback only. The gRPC server runs Bash and the file
// tools with this process's privileges, so the default must not be reachable
// from the network.
const defaultGRPCAddr = "127.0.0.1:50051"

// checkServeExposure refuses to start an unauthenticated server on an address
// other processes on the network can reach. insecure overrides the check for a
// deliberately isolated deployment.
func checkServeExposure(addr, token string, insecure bool) error {
	if token != "" || insecure {
		return nil
	}
	exposed, err := addrIsNetworkReachable(addr)
	if err != nil {
		return err
	}
	if !exposed {
		return nil
	}
	return fmt.Errorf(
		"refusing to serve on %s without authentication: this exposes Bash and the file tools to the network.\n"+
			"  Set OPENCLAUDE_GRPC_TOKEN=<secret> (clients send \"authorization: Bearer <secret>\"),\n"+
			"  or listen on loopback (--listen %s),\n"+
			"  or pass --insecure-no-auth if this network is trusted and isolated",
		addr, defaultGRPCAddr)
}

// addrIsNetworkReachable reports whether addr binds anything beyond loopback.
// An empty or wildcard host (":50051", "0.0.0.0:…", "[::]:…") binds every
// interface and is the case worth catching.
func addrIsNetworkReachable(addr string) (bool, error) {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return false, fmt.Errorf("listen address %q: %w", addr, err)
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return true, nil // ":50051" binds every interface
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsUnspecified() {
			return true, nil
		}
		return !ip.IsLoopback(), nil
	}
	if strings.EqualFold(host, "localhost") {
		return false, nil
	}
	// A hostname that resolves anywhere off-loopback is reachable.
	ips, err := net.LookupIP(host)
	if err != nil {
		return true, nil // cannot prove it is loopback, so treat it as exposed
	}
	for _, ip := range ips {
		if !ip.IsLoopback() {
			return true, nil
		}
	}
	return false, nil
}
