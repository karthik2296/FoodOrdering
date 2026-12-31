package api

import (
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

const attemptWindow = 15 * time.Minute

// Attempts allowed per window. An IP address can be shared by many customers,
// and a limit on the email alone lets a stranger lock its owner out, so both are loose.
const (
	maxPerIP         = 50
	maxPerEmail      = 100
	maxPerIPAndEmail = 10
)

var errTooMany = httpError{http.StatusTooManyRequests, "too_many_requests", "too many attempts; try again in 15 minutes"}

func (s *Server) limit(r *http.Request, key string, most int) error {
	n, err := s.store.Attempt(r.Context(), key, attemptWindow)
	if err == nil && n > most {
		err = errTooMany
	}
	return err
}

// limitKey hashes its parts, so keys have a fixed size and hold no email addresses.
func limitKey(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

// clientIP identifies the caller. Clients can send their own X-Forwarded-For, so
// only the last entry, which the proxy in front of us adds, is believed.
func (s *Server) clientIP(r *http.Request) string {
	raw, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		raw = r.RemoteAddr
	}
	if values := r.Header.Values("X-Forwarded-For"); s.opts.BehindProxy && len(values) > 0 {
		last := values[len(values)-1]
		raw = strings.TrimSpace(last[strings.LastIndex(last, ",")+1:])
	}
	ip, err := netip.ParseAddr(raw)
	if err != nil {
		return raw
	}
	ip = ip.Unmap()
	if ip.Is6() { // one customer usually has a whole /64
		if p, err := ip.WithZone("").Prefix(64); err == nil {
			return p.String()
		}
	}
	return ip.String()
}
