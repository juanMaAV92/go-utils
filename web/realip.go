package web

import (
	"net/http"
	"net/netip"
)

// ClientIP returns the address of the client: the one found by RealIP or, without
// that middleware, the one of the connection.
func ClientIP(r *http.Request) netip.Addr {
	if s := stateOf(r.Context()); s != nil && s.clientIP.IsValid() {
		return s.clientIP
	}
	return connectionIP(r)
}

func connectionIP(r *http.Request) netip.Addr {
	addr, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}
	}
	return addr.Addr().Unmap().WithZone("")
}
