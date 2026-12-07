package tripcommands

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"

	domain "github.com/l3ssthanthree/avito_labs/internal/domain/trip"
)

var errInvalidJSON = errors.New("invalid JSON or field format")

func invalidCommandDescription(err error) string {
	if errors.Is(err, errInvalidJSON) {
		return errInvalidJSON.Error()
	}
	return err.Error()
}

type coordinates struct {
	Latitude  *float64 `json:"latitude"`
	Longitude *float64 `json:"longitude"`
}
type command struct {
	ID       uuid.UUID    `json:"command_id"`
	UserID   uuid.UUID    `json:"user_id"`
	DriverID uuid.UUID    `json:"driver_id"`
	Start    *coordinates `json:"start_point"`
	End      *coordinates `json:"end_point"`
	Price    *int64       `json:"price"`
	IssuedAt *time.Time   `json:"issued_at"`
}

func decode(body []byte) (command, domain.CreateInput, error) {
	var cmd command
	if len(body) > 1<<20 {
		return cmd, domain.CreateInput{}, fmt.Errorf("command exceeds 1 MiB")
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	if err := decoder.Decode(&cmd); err != nil {
		return cmd, domain.CreateInput{}, fmt.Errorf("%w: %w", errInvalidJSON, err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return cmd, domain.CreateInput{}, fmt.Errorf("command must contain one JSON object")
	}
	if cmd.ID == uuid.Nil || cmd.IssuedAt == nil || cmd.Price == nil || cmd.Start == nil || cmd.End == nil ||
		cmd.Start.Latitude == nil || cmd.Start.Longitude == nil || cmd.End.Latitude == nil || cmd.End.Longitude == nil {
		return cmd, domain.CreateInput{}, fmt.Errorf("command contains missing or null required fields")
	}
	input := domain.CreateInput{
		UserID: cmd.UserID, DriverID: cmd.DriverID, Price: *cmd.Price,
		StartPoint: domain.Coordinates{Latitude: *cmd.Start.Latitude, Longitude: *cmd.Start.Longitude},
		EndPoint:   domain.Coordinates{Latitude: *cmd.End.Latitude, Longitude: *cmd.End.Longitude},
	}
	if err := input.Validate(); err != nil {
		return cmd, input, err
	}
	return cmd, input, nil
}
