package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"

	"lever/internal/cloudclient"
	"lever/internal/relay"
)

const mobileLeasesKey = "lever.cloud.connect-leases.v1"

// cloudCfgMu serializes cache updates with sign-out. Never hold it across a
// network request. Replacing a slot also detaches any pending mint for it.
type mobileLeaseCache struct {
	Origin, Account, Device string
	Hosts                   map[string]*mobileLease
}

type mobileLease struct {
	cloudclient.ConnectTicket
	flight       singleflight.Group
	refreshAfter time.Time
}

func (c *core) currentCloudClient(cli *cloudclient.Client, account string) bool {
	c.cloudCliMu.Lock()
	defer c.cloudCliMu.Unlock()
	return c.cloudCli == cli && c.cloudCliAccountID == account
}

func (c *core) clearMobileLeasesLocked() {
	c.cloudLeases = nil
	_ = c.secretDelete(mobileLeasesKey)
}

func (c *core) mobileLeasesLocked() *mobileLeaseCache {
	if c.cloudLeases == nil {
		var cache mobileLeaseCache
		if raw, err := c.secretGet(mobileLeasesKey); err == nil {
			if json.Unmarshal(raw, &cache) != nil {
				cache = mobileLeaseCache{}
			}
		}
		c.cloudLeases = &cache
	}
	return c.cloudLeases
}

func (c *core) persistMobileLeasesLocked() {
	cache := c.cloudLeases
	// Omit expired tickets and empty slots with a mint in progress.
	saved := *cache
	saved.Hosts = make(map[string]*mobileLease)
	for host, lease := range cache.Hosts {
		if lease != nil && lease.usable() {
			saved.Hosts[host] = lease
		}
	}
	if len(saved.Hosts) == 0 {
		_ = c.secretDelete(mobileLeasesKey)
	} else if raw, err := json.Marshal(saved); err == nil {
		_ = c.secretSet(mobileLeasesKey, raw)
	}
}

func (c *core) forgetMobileLease(host string) {
	c.cloudCfgMu.Lock()
	defer c.cloudCfgMu.Unlock()
	cache := c.mobileLeasesLocked()
	if cache.Hosts[host] != nil {
		delete(cache.Hosts, host)
		c.persistMobileLeasesLocked()
	}
}

func (l *mobileLease) usable() bool {
	return l.Reusable && l.Ticket != "" && time.Until(l.ExpiresAt) > 15*time.Second
}

// knownCloudRelayForHost returns the best-known Cloud Relay node ID and region
// for hostID, preferring the active connect-ticket lease and falling back to
// the cached Cloud device directory.
func (c *core) knownCloudRelayForHost(hostID string) (relayNodeID, relayRegion string) {
	if hostID == "" {
		return "", ""
	}
	c.cloudCfgMu.Lock()
	cfg := c.loadMobileCloudConfigLocked()
	var leaseRelayID, leaseRegion, customURL string
	if cfg.Enabled && cfg.AccountID != "" {
		cache := c.mobileLeasesLocked()
		if cache.Account == cfg.AccountID {
			if slot := cache.Hosts[hostID]; slot != nil {
				customURL = strings.TrimSpace(slot.CustomRelayURL)
				leaseRelayID = strings.TrimSpace(slot.Relay.ID)
				leaseRegion = strings.TrimSpace(slot.Relay.Region)
			}
		}
	}
	c.cloudCfgMu.Unlock()
	if customURL != "" {
		if u, err := url.Parse(customURL); err == nil && u.Host != "" {
			return u.Host, ""
		}
	}
	if leaseRelayID != "" || leaseRegion != "" {
		return leaseRelayID, leaseRegion
	}
	if cfg.AccountID != "" {
		statusCache := c.loadMobileCloudStatusCache(cfg.AccountID)
		for _, dev := range statusCache.Devices {
			if dev.ID == hostID {
				if custom := strings.TrimSpace(dev.CustomRelayURL); custom != "" {
					if u, err := url.Parse(custom); err == nil && u.Host != "" {
						return u.Host, ""
					}
				}
				return strings.TrimSpace(dev.RelayNodeID), strings.TrimSpace(dev.RelayRegion)
			}
		}
	}
	return "", ""
}

type failedRelayDial struct {
	ticket string
	auth   bool
}

// An auth failure invalidates only the rejected ticket. A network failure
// requests a route update without discarding a still usable credential.
func (c *core) getOrMintMobileConnectTicket(ctx context.Context, cli *cloudclient.Client, target string, failed *failedRelayDial) (cloudclient.ConnectTicket, error) {
	c.cloudCfgMu.Lock()
	cfg := c.loadMobileCloudConfigLocked()
	if !c.currentCloudClient(cli, cfg.AccountID) || cfg.AccountID == "" || !cfg.Enabled || !cfg.Registered || cfg.AccessToken == "" || cfg.ControlPlaneURL != cli.BaseURL {
		c.cloudCfgMu.Unlock()
		return cloudclient.ConnectTicket{}, context.Canceled
	}
	cache := c.mobileLeasesLocked()
	if cache.Hosts == nil || cache.Origin != cli.BaseURL || cache.Account != cfg.AccountID || cache.Device != cli.DeviceID {
		cache = &mobileLeaseCache{Origin: cli.BaseURL, Account: cfg.AccountID, Device: cli.DeviceID, Hosts: make(map[string]*mobileLease)}
		c.cloudLeases = cache
	}
	slot := cache.Hosts[target]
	if slot == nil {
		slot = &mobileLease{}
		cache.Hosts[target] = slot
	}
	if failed != nil && failed.auth && slot.Ticket == failed.ticket {
		slot.ConnectTicket = cloudclient.ConnectTicket{}
		c.persistMobileLeasesLocked()
	}
	cached := slot.ConnectTicket
	usable := slot.usable()
	refresh := time.Until(cached.ExpiresAt) <= 2*time.Minute
	if failed != nil {
		refresh = failed.ticket == cached.Ticket
	}
	if usable && (!refresh || time.Now().Before(slot.refreshAfter)) {
		c.cloudCfgMu.Unlock()
		return cached, nil
	}
	slot.refreshAfter = time.Now().Add(15 * time.Second)
	result := slot.flight.DoChan("mint", func() (any, error) {
		return c.mintMobileLease(ctx, cli, target, cache, slot)
	})
	c.cloudCfgMu.Unlock()
	if usable && failed == nil {
		return cached, nil
	}
	select {
	case res := <-result:
		if res.Err != nil {
			return cloudclient.ConnectTicket{}, res.Err
		}
		return res.Val.(cloudclient.ConnectTicket), nil
	case <-ctx.Done():
		return cloudclient.ConnectTicket{}, ctx.Err()
	}
}

func (c *core) mintMobileLease(ctx context.Context, cli *cloudclient.Client, target string, cache *mobileLeaseCache, slot *mobileLease) (cloudclient.ConnectTicket, error) {
	mintCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	ct, err := cli.MintConnectTicket(mintCtx, target, relay.ProtocolMTLS)
	c.cloudCfgMu.Lock()
	defer c.cloudCfgMu.Unlock()
	if cache != c.cloudLeases || cache.Hosts[target] != slot || !c.currentCloudClient(cli, cache.Account) {
		if err != nil {
			return cloudclient.ConnectTicket{}, err
		}
		return cloudclient.ConnectTicket{}, context.Canceled
	}
	if err != nil {
		var api *cloudclient.APIError
		if errors.As(err, &api) {
			switch api.Status {
			case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusPaymentRequired:
				delete(cache.Hosts, target)
				c.persistMobileLeasesLocked()
			}
		}
		return cloudclient.ConnectTicket{}, err
	}
	if ct.Reusable {
		slot.ConnectTicket = ct
	} else {
		delete(cache.Hosts, target)
	}
	c.persistMobileLeasesLocked()
	return ct, nil
}
