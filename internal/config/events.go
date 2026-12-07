package config

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

type GRPCConfig struct {
	Addr              string
	WatchBuffer       int
	WatchDrainTimeout time.Duration
}

type BrokerConfig struct {
	Brokers       []string
	EventsTopic   string
	CommandsTopic string
	DLQTopic      string
	Group         string
	Timeout       time.Duration
	Workers       int
	BatchSize     int
	BatchTimeout  time.Duration
}

func loadEvents() (GRPCConfig, BrokerConfig, error) {
	var rpc GRPCConfig
	var broker BrokerConfig
	for name, target := range map[string]*string{
		"GRPC_ADDR": &rpc.Addr, "TRIP_EVENTS_TOPIC": &broker.EventsTopic,
		"TRIP_COMMANDS_TOPIC": &broker.CommandsTopic, "TRIP_COMMANDS_DLQ_TOPIC": &broker.DLQTopic,
		"CONSUMER_GROUP": &broker.Group,
	} {
		value, err := required(name)
		if err != nil {
			return rpc, broker, err
		}
		if strings.TrimSpace(value) != value {
			return rpc, broker, fmt.Errorf("%s must not contain surrounding whitespace", name)
		}
		*target = value
	}
	if err := validateAddress("GRPC_ADDR", rpc.Addr, true); err != nil {
		return rpc, broker, err
	}
	watchDrainTimeout, err := duration("GRPC_WATCH_DRAIN_TIMEOUT")
	if err != nil {
		return rpc, broker, err
	}
	rpc.WatchDrainTimeout = watchDrainTimeout
	raw, err := required("BROKER_BROKERS")
	if err != nil {
		return rpc, broker, err
	}
	for endpoint := range strings.SplitSeq(raw, ",") {
		endpoint = strings.TrimSpace(endpoint)
		if err := validateAddress("BROKER_BROKERS", endpoint, false); err != nil {
			return rpc, broker, err
		}
		broker.Brokers = append(broker.Brokers, endpoint)
	}
	broker.Timeout, err = duration("BROKER_REQUEST_TIMEOUT")
	if err != nil {
		return rpc, broker, err
	}
	broker.BatchTimeout, err = duration("CONSUMER_BATCH_TIMEOUT")
	if err != nil {
		return rpc, broker, err
	}
	for name, target := range map[string]*int{
		"CONSUMER_WORKERS": &broker.Workers, "CONSUMER_BATCH_SIZE": &broker.BatchSize, "GRPC_WATCH_BUFFER": &rpc.WatchBuffer,
	} {
		value, err := integer(name)
		if err != nil {
			return rpc, broker, err
		}
		if value <= 0 {
			return rpc, broker, fmt.Errorf("%s must be positive", name)
		}
		*target = int(value)
	}
	if broker.EventsTopic == broker.CommandsTopic || broker.EventsTopic == broker.DLQTopic || broker.CommandsTopic == broker.DLQTopic {
		return rpc, broker, fmt.Errorf("event, command and DLQ topics must be distinct")
	}
	return rpc, broker, nil
}

func validateAddress(name, raw string, wildcard bool) error {
	host, port, err := net.SplitHostPort(raw)
	number, portErr := strconv.Atoi(port)
	if err != nil || portErr != nil || number <= 0 || number > 65535 || (!wildcard && host == "") || strings.ContainsAny(host, " /?#@\t\r\n") {
		return fmt.Errorf("%s must be host:port with a port between 1 and 65535", name)
	}
	return nil
}
