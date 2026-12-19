package trip

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/metric/noop"
	"go.uber.org/mock/gomock"

	domain "github.com/l3ssthanthree/avito_labs/internal/domain/trip"
	"github.com/l3ssthanthree/avito_labs/internal/model"
)

func TestPublishCompletedAndFailureDoesNotRollback(t *testing.T) {
	t.Parallel()
	for _, publishErr := range []error{nil, errors.New("broker unavailable")} {
		ctrl := gomock.NewController(t)
		finisher, publisher := NewMockfinisher(ctrl), NewMockpublisher(ctrl)
		at := time.Now().UTC()
		entity := domain.Restore(uuid.New(), domain.CreateInput{UserID: uuid.New(), DriverID: uuid.New(), Price: 100}, at, domain.StatusCompleted, &at)
		finisher.EXPECT().Finish(gomock.Any(), entity.ID).Return(entity, nil)
		publisher.EXPECT().Publish(gomock.Any(), gomock.Any()).DoAndReturn(func(_ any, message model.Message) error {
			var event completedEvent
			if err := json.Unmarshal(message.Value, &event); err != nil {
				t.Fatal(err)
			}
			if message.Topic != "events" || string(message.Key) != entity.ID.String() || event.TripID != entity.ID || event.EventType != "trip.completed" || event.EventID == uuid.Nil || message.Get("event_id") != event.EventID.String() || message.Get("event_type") != event.EventType || message.Get("content-type") != "application/json" || event.Price != 100 || !event.FinishedAt.Equal(at) {
				t.Fatalf("invalid event: %+v", event)
			}
			return publishErr
		})
		producer, err := New(finisher, publisher, "events", slog.New(slog.NewTextHandler(io.Discard, nil)), noop.NewMeterProvider().Meter("test"))
		if err != nil {
			t.Fatal(err)
		}
		got, err := producer.Finish(t.Context(), entity.ID)
		if err != nil || got.ID != entity.ID {
			t.Fatalf("broker error changed finish result: %v", err)
		}
	}
}

func TestFailedFinishDoesNotPublish(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)
	finisher, publisher := NewMockfinisher(ctrl), NewMockpublisher(ctrl)
	finisher.EXPECT().Finish(gomock.Any(), gomock.Any()).Return(domain.Trip{}, domain.ErrTripCompleted)
	producer, err := New(finisher, publisher, "events", slog.New(slog.NewTextHandler(io.Discard, nil)), noop.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := producer.Finish(t.Context(), uuid.New()); !errors.Is(err, domain.ErrTripCompleted) {
		t.Fatal(err)
	}
}
