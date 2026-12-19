package model

type Header struct {
	Key   string
	Value []byte
}

type Message struct {
	Topic     string
	Partition int32
	Offset    int64
	Key       []byte
	Value     []byte
	Headers   []Header
}

func (m *Message) Get(key string) string {
	for i := len(m.Headers) - 1; i >= 0; i-- {
		if m.Headers[i].Key == key {
			return string(m.Headers[i].Value)
		}
	}
	return ""
}

func (m *Message) Set(key, value string) {
	for i := len(m.Headers) - 1; i >= 0; i-- {
		if m.Headers[i].Key == key {
			m.Headers[i].Value = []byte(value)
			return
		}
	}
	m.Headers = append(m.Headers, Header{Key: key, Value: []byte(value)})
}

func (m *Message) Keys() []string {
	keys := make([]string, 0, len(m.Headers))
	for _, header := range m.Headers {
		keys = append(keys, header.Key)
	}
	return keys
}
