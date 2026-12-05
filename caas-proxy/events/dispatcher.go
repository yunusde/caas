package events

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"caas-shared/schemas"
	"github.com/segmentio/kafka-go"
)

// EventSink delivers batches of traffic events to a backend (HTTP CP or Kafka).
type EventSink interface {
	SendBatch(ctx context.Context, batch schemas.TrafficEventBatch) error
	Close() error
}

// NoopSink discards events (useful in tests or pure caching mode).
type NoopSink struct{}

func (NoopSink) SendBatch(context.Context, schemas.TrafficEventBatch) error { return nil }
func (NoopSink) Close() error                                               { return nil }

// HTTPBatchSink ships batches of events to caas-cp over HTTP.
type HTTPBatchSink struct {
	ingestURL string
	client    *http.Client
}

func NewHTTPBatchSink(cpURL string) *HTTPBatchSink {
	return &HTTPBatchSink{
		ingestURL: strings.TrimRight(cpURL, "/") + "/api/v1/proxy/ingest",
		client:    &http.Client{Timeout: 5 * time.Second},
	}
}

func (s *HTTPBatchSink) SendBatch(ctx context.Context, batch schemas.TrafficEventBatch) error {
	payload, err := json.Marshal(batch)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.ingestURL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}()

	if resp.StatusCode >= 300 {
		return fmt.Errorf("ingest returned status %d", resp.StatusCode)
	}
	return nil
}

func (s *HTTPBatchSink) Close() error { return nil }

// KafkaSink publishes traffic events to a Kafka topic.
type KafkaSink struct {
	writer *kafka.Writer
}

func NewKafkaSink(brokers []string, topic string) *KafkaSink {
	return &KafkaSink{
		writer: &kafka.Writer{
			Addr:     kafka.TCP(brokers...),
			Topic:    topic,
			Balancer: &kafka.LeastBytes{},
			Async:    false,
		},
	}
}

func (s *KafkaSink) SendBatch(ctx context.Context, batch schemas.TrafficEventBatch) error {
	msgs := make([]kafka.Message, 0, len(batch.Events))
	for _, ev := range batch.Events {
		data, err := json.Marshal(ev)
		if err != nil {
			continue
		}
		msgs = append(msgs, kafka.Message{
			Key:   []byte(ev.ServiceID + ":" + ev.Path),
			Value: data,
		})
	}
	if len(msgs) == 0 {
		return nil
	}
	return s.writer.WriteMessages(ctx, msgs...)
}

func (s *KafkaSink) Close() error {
	return s.writer.Close()
}

// Dispatcher buffers TrafficEvents in a bounded ring buffer and flushes batches asynchronously.
type Dispatcher struct {
	proxyID       string
	sink          EventSink
	buffer        chan schemas.TrafficEvent
	batchSize     int
	flushInterval time.Duration
	onDrop        func()
	onPublished   func(int)
	onFailed      func(int)
	ctx           context.Context
	cancel        context.CancelFunc
	wg            sync.WaitGroup
	closeOnce     sync.Once
	closeErr      error
}

type DispatcherOptions struct {
	ProxyID       string
	Sink          EventSink
	BufferSize    int
	BatchSize     int
	FlushInterval time.Duration
	OnDrop        func()
	OnPublished   func(int)
	OnFailed      func(int)
}

func NewDispatcher(opts DispatcherOptions) *Dispatcher {
	if opts.BufferSize <= 0 {
		opts.BufferSize = 10000
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = 200
	}
	if opts.FlushInterval <= 0 {
		opts.FlushInterval = 500 * time.Millisecond
	}
	if opts.Sink == nil {
		opts.Sink = NoopSink{}
	}

	ctx, cancel := context.WithCancel(context.Background())
	d := &Dispatcher{
		proxyID:       opts.ProxyID,
		sink:          opts.Sink,
		buffer:        make(chan schemas.TrafficEvent, opts.BufferSize),
		batchSize:     opts.BatchSize,
		flushInterval: opts.FlushInterval,
		onDrop:        opts.OnDrop,
		onPublished:   opts.OnPublished,
		onFailed:      opts.OnFailed,
		ctx:           ctx,
		cancel:        cancel,
	}

	d.wg.Add(1)
	go d.run()
	return d
}

// Enqueue adds an event without blocking. If the buffer is full, it drops the oldest event.
func (d *Dispatcher) Enqueue(ev schemas.TrafficEvent) {
	select {
	case d.buffer <- ev:
		return
	default:
		// Drop oldest to preserve freshest traffic.
		select {
		case <-d.buffer:
			if d.onDrop != nil {
				d.onDrop()
			}
		default:
		}
		select {
		case d.buffer <- ev:
		default:
			if d.onDrop != nil {
				d.onDrop()
			}
		}
	}
}

func (d *Dispatcher) run() {
	defer d.wg.Done()
	ticker := time.NewTicker(d.flushInterval)
	defer ticker.Stop()

	batch := make([]schemas.TrafficEvent, 0, d.batchSize)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		toSend := make([]schemas.TrafficEvent, len(batch))
		copy(toSend, batch)
		batch = batch[:0]

		sendCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := d.sink.SendBatch(sendCtx, schemas.TrafficEventBatch{
			ProxyID: d.proxyID,
			Events:  toSend,
		})
		cancel()

		if err != nil {
			log.Printf("[EVENTS] failed to ship batch of %d events: %v", len(toSend), err)
			if d.onFailed != nil {
				d.onFailed(len(toSend))
			}
			return
		}
		if d.onPublished != nil {
			d.onPublished(len(toSend))
		}
	}

	for {
		select {
		case <-d.ctx.Done():
			// Drain remaining buffered events.
			for {
				select {
				case ev := <-d.buffer:
					batch = append(batch, ev)
					if len(batch) >= d.batchSize {
						flush()
					}
				default:
					flush()
					return
				}
			}
		case ev := <-d.buffer:
			batch = append(batch, ev)
			if len(batch) >= d.batchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		}
	}
}

func (d *Dispatcher) Close() error {
	d.closeOnce.Do(func() {
		d.cancel()
		d.wg.Wait()
		d.closeErr = d.sink.Close()
	})
	return d.closeErr
}
