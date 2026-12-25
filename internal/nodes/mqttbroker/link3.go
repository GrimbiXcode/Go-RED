package mqttbroker

import (
	"context"
	"errors"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/eclipse/paho.mqtt.golang/packets"
)

// maxReconnect is the longest pause between two attempts to connect.
const maxReconnect = 30 * time.Second

var errRefusedSubscription = errors.New("the broker refused it")

// link3 speaks MQTT 3.1.1, and 3.1 with brokers that know no more.
type link3 struct{ client mqtt.Client }

func newLink3(n *Node) *link3 {
	opts := mqtt.NewClientOptions()
	opts.AddBroker(n.URL)
	opts.SetClientID(n.ClientID)
	if n.Username != "" {
		opts.SetUsername(n.Username)
		opts.SetPassword(n.Password)
	}
	opts.SetCleanSession(n.CleanSession)
	opts.SetKeepAlive(n.keepAlive())
	opts.SetAutoReconnect(true)
	opts.SetMaxReconnectInterval(maxReconnect)
	opts.SetConnectRetry(true)
	opts.SetConnectRetryInterval(5 * time.Second)
	opts.SetCustomOpenConnectionFn(n.open)
	opts.SetAutoAckDisabled(true) // "mqtt in" acknowledges what its flow took
	opts.SetDefaultPublishHandler(func(_ mqtt.Client, m mqtt.Message) {
		n.subs.dispatch(arrival{Publication{Topic: m.Topic(), Payload: m.Payload(), QoS: m.Qos(), Retain: m.Retained()}, m.Ack})
	})
	opts.SetOnConnectHandler(func(mqtt.Client) { n.up() })
	opts.SetConnectionLostHandler(func(mqtt.Client, error) { n.lost() })
	opts.SetConnectionNotificationHandler(func(_ mqtt.Client, event mqtt.ConnectionNotification) {
		if failed, ok := event.(mqtt.ConnectionNotificationFailed); ok {
			n.notConnected(failed.Reason)
		}
	})
	if will := n.announcement(whenLost); will != nil {
		opts.SetBinaryWill(will.Topic, will.Payload, will.QoS, will.Retain)
	}
	return &link3{mqtt.NewClient(opts)}
}

func (l *link3) connect()     { l.client.Connect() }
func (l *link3) isOpen() bool { return l.client.IsConnectionOpen() }

func (l *link3) disconnect() { l.client.Disconnect(250) }

func (l *link3) publish(_ context.Context, p Publication) token {
	return l.client.Publish(p.Topic, p.QoS, p.Retain, p.Payload)
}

func (l *link3) subscribe(filter string, qos byte) token {
	t := l.client.Subscribe(filter, qos, nil)
	if s, ok := t.(*mqtt.SubscribeToken); ok {
		return subscribeToken{s}
	}
	return t
}

func (l *link3) unsubscribe(filter string) token { return l.client.Unsubscribe(filter) }

// subscribeToken also fails if the broker answers with a refusal, which the
// library leaves to its users.
type subscribeToken struct{ *mqtt.SubscribeToken }

func (t subscribeToken) Error() error {
	if err := t.SubscribeToken.Error(); err != nil {
		return err
	}
	for _, code := range t.Result() {
		if code == 0x80 {
			return errRefusedSubscription
		}
	}
	return nil
}

// refused3 reports whether err is a broker's answer that stays the same.
func refused3(err error) bool {
	return errors.Is(err, packets.ErrorRefusedBadUsernameOrPassword) || errors.Is(err, packets.ErrorRefusedNotAuthorised) || errors.Is(err, packets.ErrorRefusedIDRejected)
}
