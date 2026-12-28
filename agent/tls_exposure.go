package main

// tlsExposure marks requests that arrive on the optional HTTPS listener as
// eligible for remote access. That listener is the only surface this agent
// publishes to the internet (WAN port-forward, or a public IPv6 address), while
// the plain HTTP port stays a home-LAN surface. Password login, origin/referer
// checks and the host check still apply, so opening the port does not publish an
// unauthenticated console.

import (
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
)

type tlsExposureState struct {
	active bool
	hosts  []string
}

var tlsExposure atomic.Value // holds *tlsExposureState

// setTLSExposureHosts enables remote access over TLS and remembers which console
// hosts the certificate covers, so a fresh install needs no site.json editing.
func setTLSExposureHosts(hosts []string) {
	st := &tlsExposureState{active: true}
	for _, h := range hosts {
		h = strings.ToLower(strings.TrimSpace(h))
		if h != "" && h != "*" {
			st.hosts = append(st.hosts, h)
		}
	}
	tlsExposure.Store(st)
}

func currentTLSExposure() *tlsExposureState {
	if v, ok := tlsExposure.Load().(*tlsExposureState); ok {
		return v
	}
	return nil
}

// tlsExposureAllowed admits any source address that reached us over TLS once the
// HTTPS listener is configured.
func tlsExposureAllowed(r *http.Request) bool {
	st := currentTLSExposure()
	return st != nil && st.active && r.TLS != nil
}

// tlsExposureHostAllowed accepts the certificate's own DNS names as console
// hosts.
func tlsExposureHostAllowed(host string) bool {
	st := currentTLSExposure()
	if st == nil {
		return false
	}
	host = strings.ToLower(strings.TrimSpace(host))
	for _, h := range st.hosts {
		if h == host {
			return true
		}
	}
	return false
}

// certDNSNamesFromFile returns the DNS names (SAN entries plus the subject CN) of
// the first certificate in a PEM chain. A wildcard entry only contributes its
// bare form; it is never expanded into a match for arbitrary subdomains.
func certDNSNamesFromFile(path string) []string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	for {
		var block *pem.Block
		block, raw = pem.Decode(raw)
		if block == nil {
			return nil
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil
		}
		names := append([]string(nil), cert.DNSNames...)
		if cn := strings.TrimSpace(cert.Subject.CommonName); cn != "" {
			names = append(names, cn)
		}
		return names
	}
}
