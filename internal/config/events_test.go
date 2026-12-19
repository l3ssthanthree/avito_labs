package config

import (
	"strings"
	"testing"
)

func TestEventsConfig(t *testing.T) {
	values := map[string]string{
		"GRPC_ADDR": ":9091", "GRPC_WATCH_BUFFER": "32", "BROKER_BROKERS": "localhost:9092, [::1]:9093",
		"BROKER_REQUEST_TIMEOUT": "3s", "CONSUMER_BATCH_TIMEOUT": "30s", "TRIP_EVENTS_TOPIC": "events",
		"TRIP_COMMANDS_TOPIC": "commands", "TRIP_COMMANDS_DLQ_TOPIC": "dlq", "CONSUMER_GROUP": "trip-service",
		"CONSUMER_WORKERS": "3", "CONSUMER_BATCH_SIZE": "100",
		"GRPC_WATCH_DRAIN_TIMEOUT": "1s",
	}
	for name, value := range values {
		t.Setenv(name, value)
	}
	if _, _, err := loadEvents(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, value string }{
		{"GRPC_ADDR", ""},
		{"GRPC_ADDR", ":0"},
		{"GRPC_ADDR", ":70000"},
		{"GRPC_ADDR", "http://localhost:9091"},
		{"BROKER_BROKERS", "localhost"},
		{"BROKER_BROKERS", "localhost:9092,"},
		{"BROKER_BROKERS", ":9092"},
		{"BROKER_REQUEST_TIMEOUT", "0s"},
		{"CONSUMER_BATCH_TIMEOUT", "-1s"},
		{"CONSUMER_WORKERS", "0"},
		{"CONSUMER_BATCH_SIZE", "-1"},
		{"GRPC_WATCH_BUFFER", "0"},
		{"GRPC_WATCH_DRAIN_TIMEOUT", "0s"},
		{"CONSUMER_GROUP", " "},
		{"TRIP_EVENTS_TOPIC", " commands"},
	} {
		t.Run(tc.name+"/"+tc.value, func(t *testing.T) {
			t.Setenv(tc.name, tc.value)
			if _, _, err := loadEvents(); err == nil || !strings.Contains(err.Error(), tc.name) {
				t.Fatalf("invalid %s accepted: %v", tc.name, err)
			}
		})
	}
	t.Setenv("TRIP_EVENTS_TOPIC", "commands")
	if _, _, err := loadEvents(); err == nil {
		t.Fatal("identical command and event topics accepted")
	}
}
