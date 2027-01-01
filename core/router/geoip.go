package router

import (
	"net"
	"strings"
	"sync"

	"github.com/oschwald/maxminddb-golang"
)

type geoIPRecord struct {
	Country struct {
		ISOCode string `maxminddb:"iso_code"`
	} `maxminddb:"country"`
	RegisteredCountry struct {
		ISOCode string `maxminddb:"iso_code"`
	} `maxminddb:"registered_country"`
}

// GeoIPResolver answers ISO country codes from a bundled Country.mmdb.
// All methods are nil-safe so callers can pass (*GeoIPResolver)(nil).
type GeoIPResolver struct {
	mu     sync.RWMutex
	reader *maxminddb.Reader
}

// OpenGeoIP opens a MaxMind MMDB database (e.g. Country.mmdb). It returns nil
// when the file is missing or invalid so Vane can continue without GeoIP.
func OpenGeoIP(path string) *GeoIPResolver {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	r, err := maxminddb.Open(path)
	if err != nil {
		return nil
	}
	return &GeoIPResolver{reader: r}
}

// LookupString returns the ISO 3166-1 alpha-2 country code for an IP string
// (e.g. "CN", "US"), or "" when unknown / unavailable.
func (g *GeoIPResolver) LookupString(ipStr string) string {
	if g == nil {
		return ""
	}
	ip := net.ParseIP(strings.Trim(strings.TrimSpace(ipStr), "[]"))
	return g.Lookup(ip)
}

// Lookup returns the country code for an IP address.
func (g *GeoIPResolver) Lookup(ip net.IP) string {
	if g == nil || ip == nil {
		return ""
	}
	g.mu.RLock()
	reader := g.reader
	g.mu.RUnlock()
	if reader == nil {
		return ""
	}
	var rec geoIPRecord
	if err := reader.Lookup(ip, &rec); err != nil {
		return ""
	}
	code := rec.Country.ISOCode
	if code == "" {
		code = rec.RegisteredCountry.ISOCode
	}
	return strings.ToUpper(strings.TrimSpace(code))
}

// Close releases the underlying mmdb reader.
func (g *GeoIPResolver) Close() error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	reader := g.reader
	g.reader = nil
	g.mu.Unlock()
	if reader != nil {
		return reader.Close()
	}
	return nil
}
