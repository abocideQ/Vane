// Package store implements Vane's local persistence on top of bbolt (pure Go,
// no CGO). It stores settings, subscriptions, permanent overrides, tiered
// learning cache entries, guard state, the user script and the system proxy
// dirty flag.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	bolt "go.etcd.io/bbolt"

	"vane/core/guard"
	"vane/core/platform"
	"vane/core/sub"
)

var (
	bucketSettings  = []byte("settings")
	bucketSubs      = []byte("subscriptions")
	bucketOverrides = []byte("overrides")
	bucketCache     = []byte("cache")
	bucketGuard     = []byte("guard")
	bucketScript    = []byte("script")
	bucketState     = []byte("state")
)

// Takeover modes (strictly mutually exclusive).
const (
	TakeoverPortOnly    = "port_only"
	TakeoverSystemProxy = "system_proxy"
	TakeoverTun         = "tun"
)

// Settings holds user-configurable options.
type Settings struct {
	MixedPort          int                 `json:"mixedPort"`
	AllowLAN           bool                `json:"allowLan"`
	Takeover           string              `json:"takeover"`
	Mode               string              `json:"mode"`
	StaggerMs          int                 `json:"staggerMs"`
	SmartFallbackProxy bool                `json:"smartFallbackProxy"`
	SelectedNode       string              `json:"selectedNode"`
	AutoStart          bool                `json:"autoStart"`
	MihomoPath         string              `json:"mihomoPath,omitempty"`
	LogLevel           string              `json:"logLevel"`
	LastTakeover       string              `json:"lastTakeover,omitempty"`
	LastMode           string              `json:"lastMode,omitempty"`
	CustomRegionGroups map[string][]string `json:"customRegionGroups,omitempty"`
}

// DefaultSettings returns Vane's out-of-the-box settings.
func DefaultSettings() Settings {
	return Settings{
		MixedPort: 7890,
		AllowLAN:  false,
		Takeover:  TakeoverPortOnly,
		Mode:      "smart",
		StaggerMs: 300,
		LogLevel:  "info",
	}
}

// Normalize clamps settings to supported ranges.
func (s *Settings) Normalize() {
	if s.MixedPort <= 0 || s.MixedPort > 65535 {
		s.MixedPort = 7890
	}
	switch s.Takeover {
	case TakeoverPortOnly, TakeoverSystemProxy, TakeoverTun:
	default:
		s.Takeover = TakeoverPortOnly
	}
	switch s.Mode {
	case "smart", "global", "direct":
	default:
		s.Mode = "smart"
	}
	if s.StaggerMs == 0 {
		s.StaggerMs = 300
	}
	if s.StaggerMs < 150 {
		s.StaggerMs = 150
	}
	if s.StaggerMs > 600 {
		s.StaggerMs = 600
	}
	if s.LogLevel == "" {
		s.LogLevel = "info"
	}
	if s.LastTakeover != TakeoverSystemProxy && s.LastTakeover != TakeoverTun {
		s.LastTakeover = ""
	}
	if s.LastMode != "smart" && s.LastMode != "global" {
		s.LastMode = ""
	}
}

// Subscription is one imported source plus its parsed mihomo nodes.
type Subscription struct {
	ID         string        `json:"id"`
	Name       string        `json:"name"`
	URL        string        `json:"url,omitempty"`
	Kind       string        `json:"kind"` // url | paste | file
	Nodes      []sub.Proxy   `json:"nodes"`
	UserInfo   *sub.UserInfo `json:"userInfo,omitempty"`
	UpdatedAt  time.Time     `json:"updatedAt"`
	AutoUpdate bool          `json:"autoUpdate"`
	LastError  string        `json:"lastError,omitempty"`
}

// Override is a permanent layer-2 host override.
type Override struct {
	Host      string    `json:"host"`
	Target    string    `json:"target"` // DIRECT | PROXY | PROXY:<Group> | REJECT
	Type      string    `json:"type,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	Source    string    `json:"source,omitempty"`
}

// CacheEntry is a tiered learning cache record.
type CacheEntry struct {
	Host      string    `json:"host"`
	Decision  string    `json:"decision"` // DIRECT | PROXY | REJECT
	Reason    string    `json:"reason"`
	UpdatedAt time.Time `json:"updatedAt"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// DirtyFlag records that Vane enabled the system proxy and remembers the
// original state so it can be restored after a crash or forced kill.
type DirtyFlag struct {
	State platform.SystemProxyState `json:"state"`
	Addr  string                    `json:"addr"`
	Since time.Time                 `json:"since"`
}

// Store wraps the bbolt database.
type Store struct {
	db   *bolt.DB
	path string
	now  func() time.Time
	mu   sync.Mutex
}

// Open opens (or creates) the bbolt database at path.
func Open(path string) (*Store, error) {
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: 3 * time.Second})
	if err != nil {
		return nil, fmt.Errorf("open store %s: %w", path, err)
	}
	err = db.Update(func(tx *bolt.Tx) error {
		for _, b := range [][]byte{bucketSettings, bucketSubs, bucketOverrides, bucketCache, bucketGuard, bucketScript, bucketState} {
			if _, err := tx.CreateBucketIfNotExists(b); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db, path: path, now: time.Now}, nil
}

// SetClock overrides the time source (used by deterministic TTL tests).
func (s *Store) SetClock(fn func() time.Time) {
	s.mu.Lock()
	if fn == nil {
		fn = time.Now
	}
	s.now = fn
	s.mu.Unlock()
}

func (s *Store) nowTime() time.Time {
	s.mu.Lock()
	fn := s.now
	s.mu.Unlock()
	return fn()
}

// Close closes the database.
func (s *Store) Close() error {
	if s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Path returns the database file path.
func (s *Store) Path() string { return s.path }

func putJSON(b *bolt.Bucket, key string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return b.Put([]byte(key), data)
}

func getJSON(b *bolt.Bucket, key string, v any) (bool, error) {
	data := b.Get([]byte(key))
	if data == nil {
		return false, nil
	}
	if err := json.Unmarshal(data, v); err != nil {
		return true, err
	}
	return true, nil
}

// GetSettings loads settings or defaults when unset.
func (s *Store) GetSettings() (Settings, error) {
	out := DefaultSettings()
	err := s.db.View(func(tx *bolt.Tx) error {
		ok, err := getJSON(tx.Bucket(bucketSettings), "settings", &out)
		if err != nil {
			return err
		}
		if !ok {
			out = DefaultSettings()
		}
		return nil
	})
	out.Normalize()
	return out, err
}

// SaveSettings persists settings.
func (s *Store) SaveSettings(v Settings) error {
	v.Normalize()
	return s.db.Update(func(tx *bolt.Tx) error {
		return putJSON(tx.Bucket(bucketSettings), "settings", v)
	})
}

// ListSubscriptions returns all subscriptions ordered by creation.
func (s *Store) ListSubscriptions() ([]Subscription, error) {
	var out []Subscription
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketSubs).ForEach(func(k, v []byte) error {
			var sub Subscription
			if err := json.Unmarshal(v, &sub); err != nil {
				return err
			}
			out = append(out, sub)
			return nil
		})
	})
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.Before(out[j].UpdatedAt) })
	return out, err
}

// GetSubscription loads one subscription by ID.
func (s *Store) GetSubscription(id string) (*Subscription, error) {
	var sub Subscription
	found := false
	err := s.db.View(func(tx *bolt.Tx) error {
		ok, err := getJSON(tx.Bucket(bucketSubs), id, &sub)
		if err != nil {
			return err
		}
		found = ok
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("subscription %q not found", id)
	}
	return &sub, nil
}

// SaveSubscription inserts or updates a subscription.
func (s *Store) SaveSubscription(v Subscription) error {
	if v.ID == "" {
		return errors.New("subscription id is required")
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		return putJSON(tx.Bucket(bucketSubs), v.ID, v)
	})
}

// DeleteSubscription removes a subscription.
func (s *Store) DeleteSubscription(id string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketSubs).Delete([]byte(id))
	})
}

// ErrSubscriptionConflict means a subscription was deleted or updated while a
// refresh was in flight.
var ErrSubscriptionConflict = errors.New("subscription changed or deleted")

// SaveSubscriptionIfCurrent updates a subscription only when it still exists
// and its UpdatedAt matches expected. This prevents stale refreshes from
// resurrecting deleted subscriptions or overwriting newer data.
func (s *Store) SaveSubscriptionIfCurrent(v Subscription, expected time.Time) error {
	if v.ID == "" {
		return errors.New("subscription id is required")
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucketSubs)
		raw := b.Get([]byte(v.ID))
		if raw == nil {
			return ErrSubscriptionConflict
		}
		var cur Subscription
		if err := json.Unmarshal(raw, &cur); err != nil {
			return err
		}
		if !cur.UpdatedAt.Equal(expected) {
			return ErrSubscriptionConflict
		}
		return putJSON(b, v.ID, v)
	})
}

// GetScript returns the stored script source ("" if never saved).
func (s *Store) GetScript() (string, error) {
	var out string
	err := s.db.View(func(tx *bolt.Tx) error {
		v := tx.Bucket(bucketScript).Get([]byte("source"))
		if v != nil {
			out = string(v)
		}
		return nil
	})
	return out, err
}

// SetScript persists the script source.
func (s *Store) SetScript(src string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketScript).Put([]byte("source"), []byte(src))
	})
}

// ListOverrides returns all permanent overrides sorted by host.
func (s *Store) ListOverrides() ([]Override, error) {
	var out []Override
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketOverrides).ForEach(func(k, v []byte) error {
			var o Override
			if err := json.Unmarshal(v, &o); err != nil {
				return err
			}
			out = append(out, o)
			return nil
		})
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Host < out[j].Host })
	return out, err
}

// UpsertOverride stores a permanent override keyed by lower-cased host.
func (s *Store) UpsertOverride(o Override) error {
	o.Host = NormalizeHostKey(o.Host)
	if o.Host == "" {
		return errors.New("override host is required")
	}
	if o.CreatedAt.IsZero() {
		o.CreatedAt = s.nowTime()
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		return putJSON(tx.Bucket(bucketOverrides), o.Host, o)
	})
}

// DeleteOverride removes a permanent override.
func (s *Store) DeleteOverride(host string) error {
	key := NormalizeHostKey(host)
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketOverrides).Delete([]byte(key))
	})
}

// CacheGet looks up a non-expired cache entry.
func (s *Store) CacheGet(host string) (CacheEntry, bool, error) {
	key := NormalizeHostKey(host)
	var entry CacheEntry
	found := false
	now := s.nowTime()
	err := s.db.View(func(tx *bolt.Tx) error {
		ok, err := getJSON(tx.Bucket(bucketCache), key, &entry)
		if err != nil || !ok {
			return err
		}
		if !entry.ExpiresAt.After(now) {
			return nil
		}
		found = true
		return nil
	})
	if err != nil {
		return CacheEntry{}, false, err
	}
	return entry, found, nil
}

// CacheSet stores a learning cache entry.
func (s *Store) CacheSet(e CacheEntry) error {
	e.Host = NormalizeHostKey(e.Host)
	if e.Host == "" {
		return errors.New("cache host is required")
	}
	if e.UpdatedAt.IsZero() {
		e.UpdatedAt = s.nowTime()
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		return putJSON(tx.Bucket(bucketCache), e.Host, e)
	})
}

// CacheDelete removes one cache entry.
func (s *Store) CacheDelete(host string) error {
	key := NormalizeHostKey(host)
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketCache).Delete([]byte(key))
	})
}

// CacheList returns all cache entries (including expired ones).
func (s *Store) CacheList() ([]CacheEntry, error) {
	var out []CacheEntry
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketCache).ForEach(func(k, v []byte) error {
			var e CacheEntry
			if err := json.Unmarshal(v, &e); err != nil {
				return err
			}
			out = append(out, e)
			return nil
		})
	})
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out, err
}

// CachePrune deletes expired entries and returns how many were removed.
func (s *Store) CachePrune() (int, error) {
	now := s.nowTime()
	removed := 0
	err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucketCache)
		var keys [][]byte
		err := b.ForEach(func(k, v []byte) error {
			var e CacheEntry
			if json.Unmarshal(v, &e) == nil && !e.ExpiresAt.After(now) {
				keys = append(keys, append([]byte(nil), k...))
			}
			return nil
		})
		if err != nil {
			return err
		}
		for _, k := range keys {
			if err := b.Delete(k); err != nil {
				return err
			}
			removed++
		}
		return nil
	})
	return removed, err
}

// GetGuardState loads guard state (zero value when unset).
func (s *Store) GetGuardState() (guard.State, error) {
	var st guard.State
	err := s.db.View(func(tx *bolt.Tx) error {
		_, err := getJSON(tx.Bucket(bucketGuard), "state", &st)
		return err
	})
	return st, err
}

// SaveGuardState persists guard state.
func (s *Store) SaveGuardState(st guard.State) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return putJSON(tx.Bucket(bucketGuard), "state", st)
	})
}

// GetDirtyFlag returns the system proxy dirty flag, or nil if clean.
func (s *Store) GetDirtyFlag() (*DirtyFlag, error) {
	var df DirtyFlag
	found := false
	err := s.db.View(func(tx *bolt.Tx) error {
		ok, err := getJSON(tx.Bucket(bucketState), "sysproxy_dirty", &df)
		if err != nil {
			return err
		}
		found = ok
		return nil
	})
	if err != nil || !found {
		return nil, err
	}
	return &df, nil
}

// SetDirtyFlag writes the system proxy dirty flag.
func (s *Store) SetDirtyFlag(df DirtyFlag) error {
	if df.Since.IsZero() {
		df.Since = s.nowTime()
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		return putJSON(tx.Bucket(bucketState), "sysproxy_dirty", df)
	})
}

// ClearDirtyFlag removes the system proxy dirty flag.
func (s *Store) ClearDirtyFlag() error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketState).Delete([]byte("sysproxy_dirty"))
	})
}

// NormalizeHostKey canonicalizes a hostname for map keys.
func NormalizeHostKey(host string) string {
	h := strings.TrimSpace(strings.ToLower(host))
	h = strings.TrimSuffix(h, ".")
	return h
}
