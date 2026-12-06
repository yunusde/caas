package syncclient

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"caas-proxy/router"
	"caas-proxy/telemetry"
	"caas-shared/rules"
	"caas-shared/schemas"
)

func TestSyncOncePullsRulesServicesAndBackupRestore(t *testing.T) {
	var receivedReq schemas.SyncRequest
	var failCP atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/proxy/sync" || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if failCP.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&receivedReq); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		resp := schemas.SyncResponse{
			RulesetVersion: 3,
			Changed:        receivedReq.CurrentRulesetVersion < 3,
			Rules: []schemas.CacheRule{
				{
					RuleID:        "r-rates",
					Version:       2,
					ServiceID:     "catalog",
					Method:        "GET",
					PathPattern:   "/catalog/rates",
					RouteTemplate: "/catalog/rates",
					TTLSeconds:    30,
					Phase:         schemas.PhaseLive,
				},
			},
			Services: []schemas.ServiceRoute{
				{
					ServiceID:  "catalog",
					Upstream:   "http://catalog-upstream:3000",
					PathPrefix: "/catalog",
				},
			},
			ServerTime: time.Now().UTC(),
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	backupPath := filepath.Join(t.TempDir(), "sub", "rules-backup.json")
	rtr, err := router.NewRouter("default", "http://default:3000", nil)
	if err != nil {
		t.Fatal(err)
	}
	matcher, err := rules.NewMatcher(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	tracker := telemetry.NewTracker()
	tracker.RecordCanary(schemas.CacheRule{RuleID: "r-rates", ServiceID: "catalog", RouteTemplate: "/catalog/rates"}, "mismatch")

	cli := NewClient(Options{
		CPURL:      srv.URL,
		ProxyID:    "proxy-test-1",
		SyncMode:   "poll",
		BackupPath: backupPath,
		Matcher:    matcher,
		Router:     rtr,
		Tracker:    tracker,
	})

	// 1. Failed CP sync must restore telemetry deltas so nothing is lost.
	failCP.Store(true)
	cli.SyncOnce(context.Background())
	if cli.CurrentVersion() != 0 {
		t.Fatalf("expected version 0 after failed sync, got %d", cli.CurrentVersion())
	}

	// 2. Subsequent successful sync sends the restored deltas and applies rules + routes + backup.
	failCP.Store(false)
	cli.SyncOnce(context.Background())

	if cli.CurrentVersion() != 3 {
		t.Fatalf("expected ruleset version 3, got %d", cli.CurrentVersion())
	}
	if len(receivedReq.TelemetryDeltas) != 1 || receivedReq.TelemetryDeltas[0].CanaryMismatch != 1 {
		t.Fatalf("expected restored canary delta to be sent on retry, got %+v", receivedReq.TelemetryDeltas)
	}
	match := matcher.Match("catalog", "GET", "/catalog/rates")
	if !match.Matched || match.Rule.Phase != schemas.PhaseLive {
		t.Fatalf("expected dynamic rule applied to matcher, got %+v", match)
	}
	target, ok := rtr.Resolve(httptest.NewRequest(http.MethodGet, "http://gw/catalog/rates", nil))
	if !ok || target.ServiceID != "catalog" {
		t.Fatalf("expected dynamic service route applied to router, got %+v ok=%v", target, ok)
	}

	// 3. Cold boot with unreachable CP restores rules & routes from local JSON backup.
	rtr2, _ := router.NewRouter("default", "http://default:3000", nil)
	matcher2, _ := rules.NewMatcher(nil, nil)
	cli2 := NewClient(Options{
		CPURL:      "", // standalone / offline
		ProxyID:    "proxy-test-1",
		BackupPath: backupPath,
		Matcher:    matcher2,
		Router:     rtr2,
	})
	cli2.Start(context.Background())
	cli2.Wait()

	if cli2.CurrentVersion() != 3 {
		t.Fatalf("expected restored version 3 from backup, got %d", cli2.CurrentVersion())
	}
	if m := matcher2.Match("catalog", "GET", "/catalog/rates"); !m.Matched {
		t.Fatalf("expected rule restored from backup")
	}
	if tgt, ok := rtr2.Resolve(httptest.NewRequest(http.MethodGet, "http://gw/catalog/rates", nil)); !ok || tgt.ServiceID != "catalog" {
		t.Fatalf("expected route restored from backup")
	}
}

func TestSyncSSEPushAndConcurrentPollRaceFree(t *testing.T) {
	var version atomic.Int64
	version.Store(1)

	sseNotify := make(chan schemas.SyncStreamEvent, 16)
	sseConnected := make(chan struct{}, 4)

	var syncCalls atomic.Int32
	var mu sync.Mutex

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/proxy/sync":
			syncCalls.Add(1)
			var req schemas.SyncRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			v := version.Load()
			resp := schemas.SyncResponse{
				RulesetVersion: v,
				Changed:        req.CurrentRulesetVersion != v,
				Rules: []schemas.CacheRule{
					{
						RuleID:        "r-sse",
						Version:       v,
						PurgeEpoch:    v,
						ServiceID:     "catalog",
						Method:        "GET",
						PathPattern:   "/catalog/config",
						RouteTemplate: "/catalog/config",
						TTLSeconds:    60,
						Phase:         schemas.PhaseLive,
					},
				},
				ServerTime: time.Now().UTC(),
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)

		case "/api/v1/proxy/sync/stream":
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			flusher, ok := w.(http.Flusher)
			if !ok {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusOK)
			flusher.Flush()
			select {
			case sseConnected <- struct{}{}:
			default:
			}

			for {
				select {
				case <-r.Context().Done():
					return
				case ev := <-sseNotify:
					raw, _ := json.Marshal(ev)
					mu.Lock()
					_, _ = fmt.Fprintf(w, "event: sync\ndata: %s\n\n", raw)
					flusher.Flush()
					mu.Unlock()
				}
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	rtr, _ := router.NewRouter("catalog", "http://catalog:3000", nil)
	matcher, _ := rules.NewMatcher(nil, nil)
	tracker := telemetry.NewTracker()

	cli := NewClient(Options{
		CPURL:        srv.URL,
		ProxyID:      "proxy-sse-1",
		SyncMode:     "sse",
		PollInterval: 30 * time.Millisecond, // fast poll to stress concurrency with SSE
		BackupPath:   filepath.Join(t.TempDir(), "backup.json"),
		Matcher:      matcher,
		Router:       rtr,
		Tracker:      tracker,
	})

	ctx, cancel := context.WithCancel(context.Background())
	cli.Start(ctx)

	// Wait for SSE connection.
	select {
	case <-sseConnected:
	case <-time.After(2 * time.Second):
		cancel()
		cli.Wait()
		t.Fatalf("timed out waiting for SSE connection")
	}

	// Push multiple rapid SSE updates while poll loop is also running concurrently.
	for nextVer := int64(2); nextVer <= 5; nextVer++ {
		version.Store(nextVer)
		sseNotify <- schemas.SyncStreamEvent{
			Type:           "ruleset_updated",
			RulesetVersion: nextVer,
			Timestamp:      time.Now().UTC(),
		}
	}

	// Wait for proxy to converge on version 5.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cli.CurrentVersion() == 5 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	gotVer := cli.CurrentVersion()
	match := matcher.Match("catalog", "GET", "/catalog/config")

	cancel()
	cli.Wait()

	if gotVer != 5 {
		t.Fatalf("expected proxy to converge to version 5 via SSE, got %d", gotVer)
	}
	if !match.Matched || match.Rule.PurgeEpoch != 5 {
		t.Fatalf("expected matcher rule updated to v5/epoch5, got %+v", match)
	}
	if syncCalls.Load() < 2 {
		t.Fatalf("expected multiple sync calls, got %d", syncCalls.Load())
	}
}

func TestSyncRemoteProxyControls(t *testing.T) {
	var disableCaching atomic.Bool
	var flushEpoch atomic.Int64
	var lastReq schemas.SyncRequest

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&lastReq)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(schemas.SyncResponse{
			RulesetVersion:  1,
			Changed:         false,
			CachingDisabled: disableCaching.Load(),
			FlushEpoch:      flushEpoch.Load(),
			ServerTime:      time.Now().UTC(),
		})
	}))
	defer srv.Close()

	var appliedDisabled bool
	var flushCount int

	cli := NewClient(Options{
		CPURL:      srv.URL,
		ProxyID:    "proxy-ctrl-1",
		SyncMode:   "poll",
		ListenAddr: ":8080",
		AdminAddr:  ":9090",
		OnCachingDisabled: func(d bool) {
			appliedDisabled = d
		},
		OnFlushCache: func(_ context.Context) error {
			flushCount++
			return nil
		},
	})

	disableCaching.Store(true)
	flushEpoch.Store(1)
	cli.SyncOnce(context.Background())

	if !appliedDisabled {
		t.Fatalf("expected OnCachingDisabled(true) to be called")
	}
	if flushCount != 1 {
		t.Fatalf("expected 1 cache flush, got %d", flushCount)
	}
	if lastReq.ListenAddr != ":8080" || lastReq.AdminAddr != ":9090" {
		t.Fatalf("expected listen/admin addr metadata in SyncRequest, got %+v", lastReq)
	}

	// Second sync at same flush epoch should not flush again, and should report last_flush_epoch=1.
	cli.SyncOnce(context.Background())
	if flushCount != 1 {
		t.Fatalf("expected no duplicate flush at same epoch, got %d", flushCount)
	}
	if lastReq.LastFlushEpoch != 1 || !lastReq.CachingDisabled {
		t.Fatalf("expected reported last_flush_epoch=1 and caching_disabled=true, got %+v", lastReq)
	}
}
