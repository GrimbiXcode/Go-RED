package dto

import (
	"math"
	"strconv"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
)

// FailedMessage is a message a node failed on, kept until somebody sends it
// again or deletes it.
type FailedMessage struct {
	ID string `json:"id"`
	At string `json:"at"`
	// NodeID is the full ID of the node, with those of the subflow instances
	// it is in.
	NodeID   string `json:"nodeId"`
	NodeType string `json:"nodeType,omitempty"`
	NodeName string `json:"nodeName,omitempty"`
	Error    string `json:"error"`
	Topic    string `json:"topic,omitempty"`
	// Preview is the start of msg.payload.
	Preview string `json:"preview,omitempty"`
	// Resent is how often the message was sent again and failed again.
	Resent int `json:"resent,omitempty"`
	// LeftOut names the properties that could not be stored, such as the
	// connection of an HTTP request.
	LeftOut []string `json:"leftOut,omitempty"`
	// UnderWay is set while the message is being sent again.
	UnderWay bool `json:"underWay,omitempty"`
	// Msg is the message, only in the answer for a single one. Buffers are
	// {type: "Buffer", length, base64}.
	Msg map[string]interface{} `json:"msg,omitempty"`
}

// FailedMessages is a page of a flow's failed messages, newest first.
type FailedMessages struct {
	Total    int             `json:"total"`
	Messages []FailedMessage `json:"messages"`
}

// ResendResult says what became of sending every failed message again.
type ResendResult struct {
	Sent int `json:"sent"`
	// Left were not sent: their node is gone, or the flow is full.
	Left int `json:"left"`
}

// FailedToWire converts a failed message.
func FailedToWire(m engine.FailedMessage) FailedMessage {
	return FailedMessage{
		ID:       strconv.FormatInt(m.ID, 10),
		At:       m.At.UTC().Format(time.RFC3339Nano),
		NodeID:   m.Node,
		NodeType: m.Type,
		NodeName: m.Name,
		Error:    m.Error,
		Topic:    m.Topic,
		Preview:  m.Preview,
		Resent:   m.Resent,
		LeftOut:  m.LeftOut,
		UnderWay: m.UnderWay,
		Msg:      viewable(m.Msg),
	}
}

// viewable returns a message as JSON can show it.
func viewable(msg map[string]interface{}) map[string]interface{} {
	if msg == nil {
		return nil
	}
	return viewableValue(msg).(map[string]interface{})
}

func viewableValue(v interface{}) interface{} {
	switch v := v.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return strconv.FormatFloat(v, 'g', -1, 64)
		}
	case []byte:
		return map[string]interface{}{"type": "Buffer", "length": len(v), "base64": v}
	case []interface{}:
		out := make([]interface{}, len(v))
		for i, item := range v {
			out[i] = viewableValue(item)
		}
		return out
	case map[string]interface{}:
		out := make(map[string]interface{}, len(v))
		for k, item := range v {
			out[k] = viewableValue(item)
		}
		return out
	}
	return v
}
