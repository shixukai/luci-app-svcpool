package main

import (
	"context"
	"net"
	"time"
)

// Check the same TCP path used by the local DNS forwarder. Do not fall back
// to the system resolver, whose cache could hide a broken upstream.
func checkTCPResolver(host string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	resolver := net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp4", "127.0.0.1:15453")
	}}
	ips, err := resolver.LookupIP(ctx, "ip4", host+".")
	if err != nil {
		return false
	}
	for _, ip := range ips {
		if ip.To4() != nil && ip.IsGlobalUnicast() && !ip.IsPrivate() {
			return true
		}
	}
	return false
}
