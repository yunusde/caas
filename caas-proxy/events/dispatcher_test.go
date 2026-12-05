package events

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"caas-shared/schemas"
)

type memorySink struct {
	mu      sync.Mutex
	batches []schemas.TrafficEventBatch
	fail    bool
	blockCh chan struct{}
	closed  atomic.Int32
}

func (s *memorySink) SendBatch(ctx context.Context, batch schemas.TrafficEventBatch) error {
	if s.blockCh != nil {
		select {
		case <-s.blockCh:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail {
		return errors.New("sink error")
	}
	s.batches = append(s.batches, batch)
	return nil
}

func (s *memorySink) Close() error {
	s.closed.Add(1)
	return nil
}

func (s *memorySink) totalEvents() []schemas.TrafficEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []schemas.TrafficEvent
	for _, b := range s.batches {
		out = append(out, b.Events...)
	}
	return out
}

func TestDispatcherBatchingTimerAndGracefulDrain(t *testing.T) {
	sink := &memorySink{}
	var published atomic.Int64

	d := NewDispatcher(DispatcherOptions{
		ProxyID:       "proxy-1",
		Sink:          sink,
		BufferSize:    100,
		BatchSize:     3,
		FlushInterval: 40 * time.Millisecond,
		OnPublished:   func(n int) { published.Add(int64(n)) },
	})

	for i := 0; i < 5; i++ {
		d.Enqueue(schemas.TrafficEvent{
			ServiceID: "svc",
			Path:      "/items",
			TraceID:   string(rune('a' + i)),
		})
	}

	// Wait for batch + timer flush, then close (idempotent).
	if err := d.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if err := d.Close(); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}
	if sink.closed.Load() != 1 {
		t.Fatalf("expected sink.Close to be called once, got %d", sink.closed.Load())
	}

	got := sink.totalEvents()
	if len(got) != 5 || published.Load() != 5 {
		t.Fatalf("expected 5 published events, got len=%d published=%d", len(got), published.Load())
	}
}

func TestDispatcherRingBufferDropsOldestOnOverflow(t *testing.T) {
	block := make(chan struct{})
	sink := &memorySink{blockCh: block}
	var dropped atomic.Int64

	d := NewDispatcher(DispatcherOptions{
		ProxyID:       "proxy-1",
		Sink:          sink,
		BufferSize:    3,
		BatchSize:     1,
		FlushInterval: time.Hour,
		OnDrop:        func() { dropped.Add(1) },
	})

	// First event gets picked up immediately by run() and blocks in SendBatch.
	d.Enqueue(schemas.TrafficEvent{TraceID: "in-flight"})
	time.Sleep(25 * time.Millisecond)

	// Enqueue 5 more events into a buffer of capacity 3 -> 2 oldest ("e1", "e2") should be dropped.
	for _, id := range []string{"e1", "e2", "e3", "e4", "e5"} {
		d.Enqueue(schemas.TrafficEvent{TraceID: id})
	}

	if dropped.Load() < 2 {
		t.Fatalf("expected at least 2 drops on overflow, got %d", dropped.Load())
	}

	close(block)
	_ = d.Close()

	got := sink.totalEvents()
	seen := make(map[string]bool)
	for _, ev := range got {
		seen[ev.TraceID] = true
	}
	if !seen["e5"] || !seen["e4"] {
		t.Fatalf("expected freshest events e4, e5 to be preserved, got %+v", got)
	}
	if seen["e1"] {
		t.Fatalf("expected oldest overflow event e1 to be dropped, got %+v", got)
	}
}

func TestDispatcherOnFailedCallback(t *testing.T) {
	sink := &memorySink{fail: true}
	var failed atomic.Int64

	d := NewDispatcher(DispatcherOptions{
		ProxyID:       "proxy-1",
		Sink:          sink,
		BufferSize:    16,
		BatchSize:     2,
		FlushInterval: 20 * time.Millisecond,
		OnFailed:      func(n int) { failed.Add(int64(n)) },
	})

	d.Enqueue(schemas.TrafficEvent{TraceID: "t1"})
	d.Enqueue(schemas.TrafficEvent{TraceID: "t2"})
	_ = d.Close()

	if failed.Load() != 2 {
		t.Fatalf("expected 2 failed events recorded, got %d", failed.Load())
	}
}

func TestHTTPBatchSinkSuccessAndError(t *testing.T) {
	var received schemas.TrafficEventBatch
	var failStatus atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/proxy/ingest" || r.Method != http.MethodPost {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if failStatus.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Errorf("decode failed: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"accepted":1}`))
	}))
	defer srv.Close()

	// Include trailing slash to verify URL normalization.
	sink := NewHTTPBatchSink(srv.URL + "/")
	defer sink.Close()

	err := sink.SendBatch(context.Background(), schemas.TrafficEventBatch{
		ProxyID: "p-http",
		Events: []schemas.TrafficEvent{
			{ServiceID: "catalog", Method: "GET", Path: "/catalog/rates", ResponseStatus: 200},
		},
	})
	if err != nil {
		t.Fatalf("SendBatch failed: %v", err)
	}
	if received.ProxyID != "p-http" || len(received.Events) != 1 || received.Events[0].Path != "/catalog/rates" {
		t.Fatalf("unexpected received batch: %+v", received)
	}

	failStatus.Store(true)
	if err := sink.SendBatch(context.Background(), schemas.TrafficEventBatch{ProxyID: "p-http"}); err == nil {
		t.Fatalf("expected error on HTTP 500 from ingest endpoint")
	}
}

func TestKafkaSinkEmptyBatchNoop(t *testing.T) {
	ks := NewKafkaSink([]string{"127.0.0.1:9092"}, "caas-traffic-events")
	defer ks.Close()

	if err := ks.SendBatch(context.Background(), schemas.TrafficEventBatch{ProxyID: "p1"}); err != nil {
		t.Fatalf("expected empty batch to be a no-op, got %v", err)
	}
}
