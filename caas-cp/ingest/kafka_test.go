package ingest

import (
	"encoding/json"
	"testing"

	"caas-shared/schemas"
)

func TestDecodeKafkaPayload(t *testing.T) {
	single := schemas.TrafficEvent{
		ServiceID:      "catalog-api",
		Method:         "GET",
		Path:           "/catalog/config",
		ResponseStatus: 200,
		ResponseHash:   "abc123",
	}
	rawSingle, _ := json.Marshal(single)
	got := DecodeKafkaPayload(rawSingle)
	if len(got) != 1 || got[0].Path != "/catalog/config" {
		t.Fatalf("expected 1 decoded single event, got %+v", got)
	}

	batch := schemas.TrafficEventBatch{
		ProxyID: "proxy-1",
		Events: []schemas.TrafficEvent{
			single,
			{ServiceID: "catalog-api", Method: "GET", Path: "/catalog/rates", ResponseStatus: 200},
		},
	}
	rawBatch, _ := json.Marshal(batch)
	gotBatch := DecodeKafkaPayload(rawBatch)
	if len(gotBatch) != 2 || gotBatch[1].Path != "/catalog/rates" {
		t.Fatalf("expected 2 decoded batch events, got %+v", gotBatch)
	}

	if bad := DecodeKafkaPayload([]byte("{not-json")); len(bad) != 0 {
		t.Fatalf("expected empty slice on malformed payload, got %+v", bad)
	}
}
