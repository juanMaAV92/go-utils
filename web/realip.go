package web

import (
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"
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

// ParsePrefixes reads networks such as "10.0.0.0/8". A single address also works.
func ParsePrefixes(cidrs []string) ([]netip.Prefix, error) {
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, text := range cidrs {
		text = strings.TrimSpace(text)
		if addr, err := netip.ParseAddr(text); err == nil {
			addr = addr.Unmap()
			out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
			continue
		}
		prefix, err := netip.ParsePrefix(text)
		if err != nil {
			return nil, fmt.Errorf("web: %q is not a network such as 10.0.0.0/8", text)
		}
		out = append(out, prefix.Masked())
	}
	return out, nil
}

// RealIP finds the client behind the trusted proxies in X-Forwarded-For. It reads
// the header from right to left and stops at the first address that is not a
// trusted proxy, because the client can write anything on the left. Without
// trusted proxies it ignores the header.
func RealIP(trusted []netip.Prefix) Middleware {
	isTrusted := func(addr netip.Addr) bool {
		return slices.ContainsFunc(trusted, func(p netip.Prefix) bool { return p.Contains(addr) })
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w, r = withState(w, r)
			ip := connectionIP(r)
			if isTrusted(ip) {
				hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
				for _, hop := range slices.Backward(hops) {
					addr, ok := parseHop(hop)
					if !ok {
						break
					}
					ip = addr
					if !isTrusted(ip) {
						break
					}
				}
			}
			stateOf(r.Context()).clientIP = ip
			next.ServeHTTP(w, r)
		})
	}
}

// parseHop reads an address with or without a port.
func parseHop(s string) (netip.Addr, bool) {
	s = strings.TrimSpace(s)
	addr, err := netip.ParseAddr(s)
	if err != nil {
		withPort, err := netip.ParseAddrPort(s)
		if err != nil {
			return netip.Addr{}, false
		}
		addr = withPort.Addr()
	}
	return addr.Unmap().WithZone(""), true
}
