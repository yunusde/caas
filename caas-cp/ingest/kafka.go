package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"time"

	"caas-cp/config"
	"caas-shared/schemas"
	"github.com/segmentio/kafka-go"
)

// BatchIngester handles batches of observed TrafficEvents (implemented by analyzer.Analyzer).
type BatchIngester interface {
	IngestBatch(ctx context.Context, events []schemas.TrafficEvent, source string) (int, error)
}

// KafkaConsumer reads TrafficEvent messages from a Kafka topic and forwards them to the Analyzer.
type KafkaConsumer struct {
	reader   *kafka.Reader
	ingester BatchIngester
}

// NewKafkaConsumer initializes a Kafka consumer group reader using segmentio/kafka-go.
func NewKafkaConsumer(cfg config.KafkaIngestConfig, ingester BatchIngester) *KafkaConsumer {
	reader := kafka.NewReader(kafka.ReaderConfig{
		Brokers:                cfg.Brokers,
		Topic:                  cfg.Topic,
		GroupID:                cfg.GroupID,
		StartOffset:            kafka.FirstOffset,
		MinBytes:               1,
		MaxBytes:               10e6,
		MaxWait:                500 * time.Millisecond,
		CommitInterval:         time.Second,
		WatchPartitionChanges:  true,
		PartitionWatchInterval: 2 * time.Second,
		ErrorLogger: kafka.LoggerFunc(func(msg string, args ...any) {
			log.Printf("[INGEST/KAFKA] "+msg, args...)
		}),
	})
	return &KafkaConsumer{
		reader:   reader,
		ingester: ingester,
	}
}

// Run blocks consuming messages from Kafka until ctx is cancelled.
func (c *KafkaConsumer) Run(ctx context.Context) error {
	defer func() {
		if err := c.reader.Close(); err != nil {
			log.Printf("[INGEST/KAFKA] close reader error: %v", err)
		}
	}()

	log.Printf("[INGEST/KAFKA] consuming topic=%s", c.reader.Config().Topic)
	for {
		msg, err := c.reader.FetchMessage(ctx)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
				return nil
			}
			log.Printf("[INGEST/KAFKA] fetch error: %v", err)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(time.Second):
			}
			continue
		}

		events := DecodeKafkaPayload(msg.Value)
		if len(events) > 0 && c.ingester != nil {
			if _, err := c.ingester.IngestBatch(ctx, events, "kafka"); err != nil {
				log.Printf("[INGEST/KAFKA] ingest error: %v", err)
			}
		}

		if err := c.reader.CommitMessages(ctx, msg); err != nil && ctx.Err() == nil {
			log.Printf("[INGEST/KAFKA] commit error: %v", err)
		}
	}
}

// DecodeKafkaPayload decodes either a single schemas.TrafficEvent (default caas-proxy KafkaSink format)
// or a schemas.TrafficEventBatch payload.
func DecodeKafkaPayload(data []byte) []schemas.TrafficEvent {
	if len(data) == 0 {
		return nil
	}

	var batch schemas.TrafficEventBatch
	if err := json.Unmarshal(data, &batch); err == nil && len(batch.Events) > 0 {
		return batch.Events
	}

	var single schemas.TrafficEvent
	if err := json.Unmarshal(data, &single); err == nil && (single.Path != "" || single.ServiceID != "") {
		return []schemas.TrafficEvent{single}
	}

	return nil
}
