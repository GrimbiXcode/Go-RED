// Package kafka provides the nodes for Apache Kafka: "kafka in" reads topics
// as a member of a consumer group, "kafka out" writes to them. The config node
// "kafka-cluster" says where the brokers are.
package kafka

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"
	"github.com/twmb/franz-go/pkg/sasl/plain"
	"github.com/twmb/franz-go/pkg/sasl/scram"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const configType = "kafka-cluster"

// The values of Cluster.Login.
const (
	loginNone   = "none"
	loginPlain  = "plain"
	loginSHA256 = "scram-sha-256"
	loginSHA512 = "scram-sha-512"
)

const (
	defaultPort = "9092"
	// checkTimeout bounds the question whether the brokers are there.
	checkTimeout = 5 * time.Second
	// causeFor is how long a reason for failures is good for other messages.
	causeFor = 3 * time.Second
)

// Cluster is the "kafka-cluster" config node. All "kafka out" nodes share one
// client, each "kafka in" has its own, because it is a member of a group.
type Cluster struct {
	Brokers        []string // host:port
	TLS            string   // ID of a tls-config node
	Login          string
	User, Password string
	ClientID       string
	CreateTopics   bool
	Timeout        time.Duration // for a message to be written

	rt *registry.NodeRuntime

	mu       sync.Mutex
	closed   bool
	producer *kgo.Client // nil until it is needed
	link     *link       // of the producer

	causeMu sync.Mutex
	cause   error // why messages could not be written, at causeAt
	causeAt time.Time
}

// SetConfig implements registry.Node.
func (n *Cluster) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.Brokers = nil
	for _, broker := range base.TrimmedList(c.StringSlice("brokers")) {
		address, err := brokerAddress(broker)
		if err != nil {
			return fmt.Errorf("kafka-cluster: %w", err)
		}
		n.Brokers = append(n.Brokers, address)
	}
	n.TLS, n.Login, n.ClientID = c.String("tls", ""), c.String("login", loginNone), strings.TrimSpace(c.String("clientId", ""))
	n.User, n.Password = c.String("user", ""), c.String("password", "")
	n.CreateTopics = c.Bool("createTopics", false)
	n.Timeout = c.Duration("timeoutMs", 10*time.Second)
	switch {
	case len(n.Brokers) == 0:
		return errors.New("kafka-cluster: the address of a broker is required")
	case n.Timeout < time.Second:
		return errors.New("kafka-cluster: the time limit must be a second at least")
	}
	switch n.Login {
	case loginNone:
	case loginPlain, loginSHA256, loginSHA512:
		if n.User == "" || n.Password == "" {
			return errors.New("kafka-cluster: a user and a password are required")
		}
	default:
		return fmt.Errorf("kafka-cluster: unknown login %q", n.Login)
	}
	return nil
}

func brokerAddress(broker string) (string, error) {
	if strings.ContainsAny(broker, "/ ") {
		return "", fmt.Errorf("%q must be a name or an address with a port, without a protocol", broker)
	}
	if host, port, err := net.SplitHostPort(broker); err == nil && host != "" && port != "" {
		return broker, nil
	}
	if strings.Count(broker, ":") == 1 {
		return "", fmt.Errorf("%q must be a name or an address with a port", broker)
	}
	return net.JoinHostPort(strings.Trim(broker, "[]"), defaultPort), nil
}

// Open implements registry.Opener. The first message connects.
func (n *Cluster) Open(rt *registry.NodeRuntime) error {
	n.rt = rt
	return nil
}

// Close implements registry.Closeable.
func (n *Cluster) Close() error {
	n.mu.Lock()
	producer := n.producer
	n.closed, n.producer = true, nil
	n.mu.Unlock()
	if producer != nil {
		producer.Close()
	}
	return nil
}

// link remembers why the last connection could not be made. The client tries
// again on its own and reports only that it took too long.
type link struct {
	mu  sync.Mutex
	err error
}

func (l *link) set(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.err = err
}

func (l *link) last() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.err
}

// client makes a client with the settings of the node.
func (n *Cluster) client(more ...kgo.Opt) (*kgo.Client, *link, error) {
	l := &link{}
	options := []kgo.Opt{
		kgo.SeedBrokers(n.Brokers...),
		// A cluster names its other brokers, so each address is checked.
		kgo.Dialer(func(ctx context.Context, _, address string) (net.Conn, error) {
			conn, err := tlsconfig.Dial(ctx, n.rt, n.TLS, net.Dialer{Timeout: checkTimeout}, address)
			if ctx.Err() == nil {
				l.set(err)
			}
			return conn, err
		}),
	}
	if n.ClientID != "" {
		options = append(options, kgo.ClientID(n.ClientID))
	} else {
		options = append(options, kgo.ClientID("go-red"))
	}
	switch n.Login {
	case loginPlain:
		options = append(options, kgo.SASL(plain.Auth{User: n.User, Pass: n.Password}.AsMechanism()))
	case loginSHA256:
		options = append(options, kgo.SASL(scram.Auth{User: n.User, Pass: n.Password}.AsSha256Mechanism()))
	case loginSHA512:
		options = append(options, kgo.SASL(scram.Auth{User: n.User, Pass: n.Password}.AsSha512Mechanism()))
	}
	client, err := kgo.NewClient(append(options, more...)...)
	return client, l, err
}

// writer returns the client of the "kafka out" nodes.
func (n *Cluster) writer() (*kgo.Client, *link, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return nil, nil, errors.New("the connection is closed")
	}
	if n.producer == nil {
		options := []kgo.Opt{
			// If one message takes too long, those behind it for the same
			// partition fail as well. That keeps the order when a buffer
			// sends them again.
			kgo.RecordDeliveryTimeout(n.Timeout),
			kgo.AllowIdempotentProduceCancellation(),
			kgo.ProduceRequestTimeout(n.Timeout),
			kgo.RequestTimeoutOverhead(checkTimeout),
			kgo.RecordPartitioner(kgo.StickyKeyPartitioner(nil)),
			// A topic that is missing does not hold up the first message for
			// another one.
			kgo.MetadataMinAge(500 * time.Millisecond),
		}
		if n.CreateTopics {
			options = append(options, kgo.AllowAutoTopicCreation())
		}
		var err error
		if n.producer, n.link, err = n.client(options...); err != nil {
			return nil, nil, err
		}
	}
	return n.producer, n.link, nil
}

// check asks the brokers whether they are there and have the topics.
func check(ctx context.Context, client *kgo.Client, l *link, topics []string) error {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	if err := client.Ping(ctx); err != nil {
		if last := l.last(); last != nil {
			err = last
		}
		return fmt.Errorf("no connection: %w", err)
	}
	if len(topics) == 0 {
		return nil
	}
	req := kmsg.NewPtrMetadataRequest()
	for _, topic := range topics {
		t := kmsg.NewMetadataRequestTopic()
		t.Topic = &topic
		req.Topics = append(req.Topics, t)
	}
	resp, err := req.RequestWith(ctx, client)
	if err != nil {
		return err
	}
	for _, t := range resp.Topics {
		if err := kerr.ErrorForCode(t.ErrorCode); err != nil && !passing(err) {
			name := ""
			if t.Topic != nil {
				name = *t.Topic
			}
			return topicError(name, err)
		}
	}
	return nil
}

// passing reports whether a cluster says err while it is sorting itself out.
func passing(err error) bool {
	return errors.Is(err, kerr.LeaderNotAvailable) || errors.Is(err, kerr.ListenerNotFound)
}

func topicError(topic string, err error) error {
	if errors.Is(err, kerr.UnknownTopicOrPartition) || errors.Is(err, kerr.UnknownTopicID) {
		return fmt.Errorf("the topic %q does not exist: %w", topic, err)
	}
	return fmt.Errorf("topic %q: %w", topic, err)
}

// why finds out what is behind a message that took too long.
func (n *Cluster) why(ctx context.Context, client *kgo.Client, l *link, err error) error {
	n.causeMu.Lock()
	defer n.causeMu.Unlock()
	if time.Since(n.causeAt) > causeFor {
		n.cause = check(ctx, client, l, nil)
		n.causeAt = time.Now()
	}
	if n.cause != nil {
		return n.cause
	}
	return fmt.Errorf("the brokers did not confirm it within %s: %w", n.Timeout, err)
}

// find returns the cluster id of a node's runtime.
func find(ctx context.Context, id string) (*Cluster, *registry.NodeRuntime, error) {
	rt, ok := base.Runtime(ctx)
	if !ok {
		return nil, nil, errors.New("no runtime available")
	}
	node, _ := rt.GetNode(id)
	c, ok := node.(*Cluster)
	if !ok {
		return nil, nil, fmt.Errorf("the kafka-cluster %q does not exist, is disabled or could not be set up", id)
	}
	return c, rt, nil
}
