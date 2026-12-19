package openobserve

import (
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"
)

// orgCacheTTL is how long a resolved organization identifier is reused; O2_ORG_CACHE_TTL overrides it, 0 disables.
var orgCacheTTL = getEnvAsDuration("O2_ORG_CACHE_TTL", 5*time.Minute)

// orgCacheEntry is one resolved organization identifier and when it stops being used.
type orgCacheEntry struct {
	identifier string
	expires    time.Time
}

var (
	orgCacheMu sync.Mutex
	orgCache   = map[string]orgCacheEntry{}
)

// orgCacheKey identifies an endpoint, a credential and an organization name without keeping the secret itself.
func (c *Client) orgCacheKey(orgName string) string {
	sum := sha256.Sum256([]byte(c.BaseURL + "\x00" + c.Username + "\x00" + c.Password + "\x00" + c.Token + "\x00" + orgName))
	return hex.EncodeToString(sum[:])
}

// cachedOrgIdentifier returns a resolution made by the same credential within the TTL.
func (c *Client) cachedOrgIdentifier(orgName string) (string, bool) {
	if orgCacheTTL <= 0 {
		return "", false
	}
	orgCacheMu.Lock()
	defer orgCacheMu.Unlock()
	e, ok := orgCache[c.orgCacheKey(orgName)]
	if !ok || time.Now().After(e.expires) {
		return "", false
	}
	return e.identifier, true
}

// storeOrgIdentifier records a successful resolution; failures are never cached, so a new organization is seen at once.
func (c *Client) storeOrgIdentifier(orgName, identifier string) {
	if orgCacheTTL <= 0 {
		return
	}
	orgCacheMu.Lock()
	defer orgCacheMu.Unlock()
	now := time.Now()
	for k, e := range orgCache {
		if now.After(e.expires) {
			delete(orgCache, k)
		}
	}
	orgCache[c.orgCacheKey(orgName)] = orgCacheEntry{identifier: identifier, expires: now.Add(orgCacheTTL)}
}
