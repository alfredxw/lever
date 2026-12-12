package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
)

type usageDelta struct {
	BytesIn  int64
	BytesOut int64
}

type usageTracker struct {
	mu     sync.Mutex
	totals map[string]usageDelta
}

func newUsageTracker() *usageTracker {
	return &usageTracker{totals: map[string]usageDelta{}}
}

func (u *usageTracker) add(accountID string, in, out int64) {
	if accountID == "" || (in <= 0 && out <= 0) {
		return
	}
	u.mu.Lock()
	cur := u.totals[accountID]
	if in > 0 {
		cur.BytesIn += in
	}
	if out > 0 {
		cur.BytesOut += out
	}
	u.totals[accountID] = cur
	u.mu.Unlock()
}

func (u *usageTracker) swap() map[string]usageDelta {
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.totals) == 0 {
		return nil
	}
	out := u.totals
	u.totals = map[string]usageDelta{}
	return out
}

func (u *usageTracker) restore(failed map[string]usageDelta) {
	if len(failed) == 0 {
		return
	}
	u.mu.Lock()
	for acc, d := range failed {
		cur := u.totals[acc]
		cur.BytesIn += d.BytesIn
		cur.BytesOut += d.BytesOut
		u.totals[acc] = cur
	}
	u.mu.Unlock()
}

// ReportUsage flushes accumulated per-account byte deltas and relay node health
// to lever-cloud's POST /v1/relay/usage endpoint. If delivery fails, unreported
// byte deltas are restored so accounting is never lost.
func (r *Relay) ReportUsage(ctx context.Context, healthy bool) error {
	if r.cfg.Mode != ModeCloud || r.cfg.ControlPlaneOrigin == "" || r.cfg.InternalToken == "" {
		return nil
	}
	deltas := r.usage.swap()
	type usageItem struct {
		AccountID string `json:"accountId"`
		BytesIn   int64  `json:"bytesIn"`
		BytesOut  int64  `json:"bytesOut"`
	}
	items := make([]usageItem, 0, len(deltas))
	for acc, d := range deltas {
		items = append(items, usageItem{
			AccountID: acc,
			BytesIn:   d.BytesIn,
			BytesOut:  d.BytesOut,
		})
	}

	type activeHostItem struct {
		AccountID string `json:"accountId"`
		DeviceID  string `json:"deviceId"`
	}
	activeHosts := make([]activeHostItem, 0)
	r.mu.RLock()
	for k := range r.hosts {
		if k.accountID != "" && k.hostID != "" {
			activeHosts = append(activeHosts, activeHostItem{
				AccountID: k.accountID,
				DeviceID:  k.hostID,
			})
		}
	}
	r.mu.RUnlock()

	type relayNodePayload struct {
		ID        string `json:"id"`
		Region    string `json:"region"`
		Endpoint  string `json:"endpoint"`
		QUICPort  int    `json:"quicPort"`
		Tier      string `json:"tier"`
		Healthy   bool   `json:"healthy"`
		LoadScore int    `json:"loadScore"`
	}
	payload := map[string]any{
		"usage":       items,
		"activeHosts": activeHosts,
	}
	if r.cfg.RelayID != "" && r.cfg.PublicEndpoint != "" {
		qp := int(r.quicPort.Load())
		if qp <= 0 {
			qp = r.cfg.AdvertiseQUICPort
		}
		if qp <= 0 {
			qp = 443
		}
		payload["relayNode"] = relayNodePayload{
			ID:        r.cfg.RelayID,
			Region:    r.cfg.Region,
			Endpoint:  r.cfg.PublicEndpoint,
			QUICPort:  qp,
			Tier:      r.cfg.Tier,
			Healthy:   healthy,
			LoadScore: r.loadScore(),
		}
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		r.usage.restore(deltas)
		return err
	}
	endpoint := strings.TrimRight(r.cfg.ControlPlaneOrigin, "/") + "/v1/relay/usage"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		r.usage.restore(deltas)
		return err
	}
	req.Header.Set("Authorization", "Bearer "+r.cfg.InternalToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.httpClient.Do(req)
	if err != nil {
		r.usage.restore(deltas)
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		r.usage.restore(deltas)
		return fmt.Errorf("control plane usage report HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	r.metrics.reportsSent.Add(1)
	return nil
}

func (r *Relay) loadScore() int {
	// Weight active data bridges slightly heavier than idle host control tunnels.
	hosts := int(r.metrics.activeHosts.Load())
	bridges := int(r.metrics.activeBridges.Load())
	return hosts + bridges*3
}
