package tripcommands

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.uber.org/mock/gomock"

	domain "github.com/l3ssthanthree/avito_labs/internal/domain/trip"
	"github.com/l3ssthanthree/avito_labs/internal/model"
)

func validCommand(t *testing.T) []byte {
	t.Helper()
	zero := 0.0
	price := int64(0)
	now := time.Now().UTC()
	cmd := command{ID: uuid.New(), UserID: uuid.New(), DriverID: uuid.New(), Start: &coordinates{&zero, &zero}, End: &coordinates{&zero, &zero}, Price: &price, IssuedAt: &now}
	body, err := json.Marshal(cmd)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestConsumeValidDuplicateAndInvalid(t *testing.T) {
	const dlqFailure = "dlq_failure"
	t.Parallel()
	for _, kind := range []string{"ok", "duplicate", "invalid", "business_error", dlqFailure} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			creator, publisher := NewMockcreator(ctrl), NewMockpublisher(ctrl)
			traces := trace.NewTracerProvider()
			defer func() { _ = traces.Shutdown(t.Context()) }()
			handler, err := New(creator, publisher, "dlq", slog.New(slog.NewTextHandler(io.Discard, nil)), traces, noop.NewMeterProvider().Meter("test"))
			if err != nil {
				t.Fatal(err)
			}
			message := model.Message{Topic: "commands", Partition: 2, Offset: 123, Key: []byte("driver"), Value: validCommand(t)}
			if kind == "invalid" || kind == dlqFailure {
				message.Value = []byte("{bad json")
			} else {
				var createErr error
				if kind == "business_error" {
					createErr = domain.ErrDriverBusy
				}
				creator.EXPECT().CreateCommand(gomock.Any(), gomock.Any(), gomock.Any()).Return(domain.Trip{}, kind == "duplicate", createErr)
			}
			if kind == "invalid" || kind == "business_error" || kind == dlqFailure {
				publisher.EXPECT().Publish(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, dlq model.Message) error {
					if dlq.Topic != "dlq" || string(dlq.Value) != string(message.Value) || string(dlq.Key) != string(message.Key) {
						t.Fatal("original message changed")
					}
					for _, key := range []string{"dlq.reason", "dlq.error", "dlq.original_topic", "dlq.original_partition", "dlq.original_offset", "dlq.occurred_at"} {
						if dlq.Get(key) == "" {
							t.Fatalf("missing %s", key)
						}
					}
					if dlq.Get("dlq.original_offset") != "123" || dlq.Get("dlq.original_partition") != "2" {
						t.Fatal("wrong source coordinates")
					}
					if kind == dlqFailure {
						return errors.New("broker unavailable")
					}
					return nil
				})
			}
			err = handler.Handle(t.Context(), message)
			if (err != nil) != (kind == dlqFailure) {
				t.Fatalf("wrong handling result: %v", err)
			}
		})
	}
}

func TestCommandParsingRequiredAndUnknownFields(t *testing.T) {
	t.Parallel()
	body := validCommand(t)
	var fields map[string]any
	if err := json.Unmarshal(body, &fields); err != nil {
		t.Fatal(err)
	}
	fields["future_field"] = "ignored"
	unknown, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := decode(unknown); err != nil {
		t.Fatalf("additive compatibility broken: %v", err)
	}
	for _, name := range []string{"command_id", "user_id", "driver_id", "start_point", "end_point", "price", "issued_at"} {
		previous := fields[name]
		fields[name] = nil
		invalid, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := decode(invalid); err == nil {
			t.Fatalf("null %s accepted", name)
		}
		fields[name] = previous
	}
	for _, body := range [][]byte{nil, []byte("null"), []byte("[]"), append(append([]byte(nil), body...), body...), []byte(`{"price":1.5}`), make([]byte, (1<<20)+1)} {
		if _, _, err := decode(body); err == nil {
			t.Fatal("invalid command accepted")
		}
	}
}

func TestInvalidCommandDescriptionDoesNotEchoInput(t *testing.T) {
	t.Parallel()
	_, _, err := decode([]byte(`{"issued_at":"private field value"}`))
	if !errors.Is(err, errInvalidJSON) || invalidCommandDescription(err) != errInvalidJSON.Error() {
		t.Fatal("invalid field error could expose input")
	}
}

func TestConsumeContinuesRemoteTrace(t *testing.T) {
	t.Parallel()
	recorder := tracetest.NewSpanRecorder()
	traces := trace.NewTracerProvider(trace.WithSpanProcessor(recorder))
	defer func() { _ = traces.Shutdown(t.Context()) }()
	ctrl := gomock.NewController(t)
	creator, publisher := NewMockcreator(ctrl), NewMockpublisher(ctrl)
	creator.EXPECT().CreateCommand(gomock.Any(), gomock.Any(), gomock.Any()).Return(domain.Trip{}, false, nil)
	handler, err := New(creator, publisher, "dlq", slog.New(slog.NewTextHandler(io.Discard, nil)), traces, noop.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	message := model.Message{Topic: "commands", Value: validCommand(t)}
	message.Set("traceparent", "00-01000000000000000000000000000000-0200000000000000-01")
	if err := handler.Handle(t.Context(), message); err != nil {
		t.Fatal(err)
	}
	spans := recorder.Ended()
	if len(spans) != 1 || spans[0].Parent().SpanID().String() != "0200000000000000" || spans[0].SpanContext().TraceID().String() != "01000000000000000000000000000000" {
		t.Fatal("Kafka trace not continued")
	}
}
