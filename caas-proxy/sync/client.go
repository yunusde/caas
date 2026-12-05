package syncclient

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"caas-proxy/router"
	"caas-proxy/telemetry"
	"caas-shared/rules"
	"caas-shared/schemas"
)

type backupSnapshot struct {
	RulesetVersion int64                  `json:"ruleset_version"`
	Rules          []schemas.CacheRule    `json:"rules"`
	Services       []schemas.ServiceRoute `json:"services"`
}

// Client handles outbound registration, telemetry reporting, and ruleset sync with caas-cp.
type Client struct {
	cpURL        string
	proxyID      string
	syncMode     string
	pollInterval time.Duration
	backupPath   string

	matcher   *rules.Matcher
	router    *router.Router
	tracker   *telemetry.Tracker
	httpCli   *http.Client
	streamCli *http.Client

	syncMu         sync.Mutex // serializes SyncOnce / snapshot applications across poll and SSE loops
	mu             sync.Mutex // guards currentVersion
	currentVersion int64
	wg             sync.WaitGroup
}

type Options struct {
	CPURL        string
	ProxyID      string
	SyncMode     string
	PollInterval time.Duration
	BackupPath   string
	Matcher      *rules.Matcher
	Router       *router.Router
	Tracker      *telemetry.Tracker
}

func NewClient(opts Options) *Client {
	if opts.PollInterval <= 0 {
		opts.PollInterval = 5 * time.Second
	}
	if opts.SyncMode == "" {
		opts.SyncMode = "sse"
	}
	return &Client{
		cpURL:        strings.TrimRight(opts.CPURL, "/"),
		proxyID:      opts.ProxyID,
		syncMode:     opts.SyncMode,
		pollInterval: opts.PollInterval,
		backupPath:   opts.BackupPath,
		matcher:      opts.Matcher,
		router:       opts.Router,
		tracker:      opts.Tracker,
		httpCli:      &http.Client{Timeout: 8 * time.Second},
		streamCli:    &http.Client{}, // no overall timeout for persistent SSE stream
	}
}

// CurrentVersion returns the last applied Control Plane ruleset version.
func (c *Client) CurrentVersion() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.currentVersion
}

// Start loads any persisted rules backup, performs an initial sync, and starts background sync loops.
func (c *Client) Start(ctx context.Context) {
	c.loadBackup()
	if c.cpURL == "" {
		log.Printf("[SYNC] control_plane.url not set; running in standalone static mode")
		return
	}

	// Immediate sync attempt on boot.
	c.SyncOnce(ctx)

	// Periodic heartbeat + telemetry flush + version check.
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		ticker := time.NewTicker(c.pollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				c.SyncOnce(ctx)
			}
		}
	}()

	// Optional SSE push notification stream for sub-second rule/purge propagation.
	if c.syncMode == "sse" {
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			c.runSSELoop(ctx)
		}()
	}
}

// Wait blocks until all background sync goroutines started by Start have exited.
func (c *Client) Wait() {
	c.wg.Wait()
}

func (c *Client) SyncOnce(ctx context.Context) {
	if c.cpURL == "" {
		return
	}
	c.syncMu.Lock()
	defer c.syncMu.Unlock()

	ver := c.CurrentVersion()

	var deltas []schemas.RuleTelemetryDelta
	if c.tracker != nil {
		deltas = c.tracker.FlushDeltas()
	}

	restoreDeltas := func() {
		if c.tracker != nil && len(deltas) > 0 {
			c.tracker.RestoreDeltas(deltas)
		}
	}

	var serviceIDs []string
	if c.router != nil {
		serviceIDs = c.router.ServiceIDs()
	}

	reqBody := schemas.SyncRequest{
		ProxyID:               c.proxyID,
		ServiceIDs:            serviceIDs,
		CurrentRulesetVersion: ver,
		TelemetryDeltas:       deltas,
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		restoreDeltas()
		return
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cpURL+"/api/v1/proxy/sync", bytes.NewReader(raw))
	if err != nil {
		restoreDeltas()
		return
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpCli.Do(req)
	if err != nil {
		restoreDeltas()
		log.Printf("[SYNC] sync with CP failed: %v", err)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		restoreDeltas()
		log.Printf("[SYNC] CP returned HTTP %d", resp.StatusCode)
		return
	}

	var syncResp schemas.SyncResponse
	if err := json.NewDecoder(resp.Body).Decode(&syncResp); err != nil {
		restoreDeltas()
		log.Printf("[SYNC] failed to decode sync response: %v", err)
		return
	}

	if syncResp.Changed {
		c.applySnapshotLocked(syncResp.RulesetVersion, syncResp.Rules, syncResp.Services)
	}
}

func (c *Client) runSSELoop(ctx context.Context) {
	backoff := time.Second
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		connected, err := c.listenSSE(ctx)
		if ctx.Err() != nil {
			return
		}
		if connected {
			backoff = time.Second
		}
		if err != nil {
			log.Printf("[SYNC] SSE stream disconnected (%v), retrying in %v", err, backoff)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 15*time.Second {
			backoff *= 2
			if backoff > 15*time.Second {
				backoff = 15 * time.Second
			}
		}
	}
}

func (c *Client) listenSSE(ctx context.Context) (bool, error) {
	streamURL := fmt.Sprintf("%s/api/v1/proxy/sync/stream?proxy_id=%s", c.cpURL, url.QueryEscape(c.proxyID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, streamURL, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Accept", "text/event-stream")

	resp, err := c.streamCli.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("status %d", resp.StatusCode)
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 256*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" {
			continue
		}

		var ev schemas.SyncStreamEvent
		if err := json.Unmarshal([]byte(payload), &ev); err == nil {
			// Skip redundant sync if we already applied this version (unless it's a purge event).
			if ev.RulesetVersion > 0 && ev.RulesetVersion <= c.CurrentVersion() && ev.Type != "purge" {
				continue
			}
		}
		c.SyncOnce(ctx)
	}
	return true, scanner.Err()
}

func (c *Client) applySnapshotLocked(version int64, dynamicRules []schemas.CacheRule, services []schemas.ServiceRoute) {
	if c.matcher != nil {
		if err := c.matcher.UpdateDynamicRules(dynamicRules); err != nil {
			log.Printf("[SYNC] failed to apply ruleset v%d: %v", version, err)
			return
		}
	}
	if c.router != nil && len(services) > 0 {
		if err := c.router.UpdateDynamicRoutes(services); err != nil {
			log.Printf("[SYNC] failed to apply dynamic service routes: %v", err)
		}
	}

	c.mu.Lock()
	c.currentVersion = version
	c.mu.Unlock()

	c.saveBackup(backupSnapshot{
		RulesetVersion: version,
		Rules:          dynamicRules,
		Services:       services,
	})
	log.Printf("[SYNC] applied ruleset v%d (%d dynamic rules, %d services)", version, len(dynamicRules), len(services))
}

func (c *Client) loadBackup() {
	if c.backupPath == "" {
		return
	}
	c.syncMu.Lock()
	defer c.syncMu.Unlock()

	data, err := os.ReadFile(c.backupPath)
	if err != nil {
		return
	}
	var snap backupSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return
	}
	if c.matcher != nil {
		if err := c.matcher.UpdateDynamicRules(snap.Rules); err != nil {
			log.Printf("[SYNC] failed to restore rules from backup %s: %v", c.backupPath, err)
			return
		}
	}
	if c.router != nil && len(snap.Services) > 0 {
		_ = c.router.UpdateDynamicRoutes(snap.Services)
	}
	c.mu.Lock()
	c.currentVersion = snap.RulesetVersion
	c.mu.Unlock()
	log.Printf("[SYNC] restored %d cached rules (v%d) from backup %s", len(snap.Rules), snap.RulesetVersion, c.backupPath)
}

func (c *Client) saveBackup(snap backupSnapshot) {
	if c.backupPath == "" {
		return
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return
	}
	dir := filepath.Dir(c.backupPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".caas-rules-backup-*.tmp")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return
	}
	if err := os.Rename(tmpPath, c.backupPath); err != nil {
		_ = os.Remove(tmpPath)
	}
}
