// Package notifychannel provides the "notify-channel" config node: a channel
// in Teams or Slack, or a webhook, that the "notify" nodes send to.
package notifychannel

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpclient"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// The kinds of a channel.
const (
	KindTeams   = "teams"
	KindSlack   = "slack"
	KindWebhook = "webhook"
)

const (
	// maxWaiting bounds the messages that wait for their turn.
	maxWaiting = 1000
	// maxCard is how many messages that wait become one in Teams and Slack.
	maxCard = 10
	tries   = 3
	// maxAnswer is how much of an answer is read.
	maxAnswer = 4 << 10
)

// timing is how patient the node is; tests are not.
type timing struct {
	request  time.Duration // for one try
	retry    time.Duration // before the second try, then twice as long
	maxAsked time.Duration // the longest wait a server can ask for
	pause    time.Duration // no messages after a failure
	between  time.Duration // between two messages in Teams or Slack
}

// Slack takes one message a second, Teams 60 in 30 seconds.
var usualTiming = timing{request: 10 * time.Second, retry: time.Second, maxAsked: 30 * time.Second, pause: 30 * time.Second, between: time.Second}

// MaxWait is how long a message can take until the channel says whether it
// was sent, if not too many wait.
const MaxWait = 3 * time.Minute

var errStopped = errors.New("the notification channel has stopped")

// Node is a channel.
type Node struct {
	kind   string
	link   string
	shared *httpclient.Shared
	timing timing

	rt       *registry.NodeRuntime
	reporter base.Reporter
	stop     context.CancelFunc
	done     chan struct{}
	ready    chan struct{}

	mu      sync.Mutex
	waiting []*post
	closed  bool
	down    error // of the last message, while the channel pauses
	until   time.Time
}

type post struct {
	msg    Message
	result chan error // gets one
	gone   <-chan struct{}
}

// Find returns the channel with the ID id.
func Find(rt *registry.NodeRuntime, id string) (*Node, error) {
	found, ok := rt.GetNode(id)
	if !ok {
		return nil, fmt.Errorf("the notification channel %q does not exist or is disabled", id)
	}
	n, ok := found.(*Node)
	if !ok {
		return nil, fmt.Errorf("node %q is not a notification channel", id)
	}
	return n, nil
}

// Post puts m behind the messages that wait already. The function it
// returns waits until m is sent; if ctx ends before m has its turn, m is not
// sent any more.
func (n *Node) Post(ctx context.Context, m Message) (wait func() error, err error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	switch {
	case n.closed || n.stop == nil:
		return nil, errStopped
	case n.down != nil && time.Now().Before(n.until):
		return nil, fmt.Errorf("not sent, the next try is at %s: %w", n.until.Format(time.TimeOnly), n.down)
	case len(n.waiting) >= maxWaiting:
		return nil, fmt.Errorf("%d messages wait for this channel already", maxWaiting)
	}
	p := &post{m, make(chan error, 1), ctx.Done()}
	n.waiting = append(n.waiting, p)
	select {
	case n.ready <- struct{}{}:
	default:
	}
	return func() error {
		select {
		case err := <-p.result:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}, nil
}

// take returns the messages to send next.
func (n *Node) take() []*post {
	n.mu.Lock()
	defer n.mu.Unlock()
	var batch []*post
	size := 0
	for len(n.waiting) > 0 {
		p := n.waiting[0]
		select {
		case <-p.gone:
			n.waiting = n.waiting[1:]
			continue
		default:
		}
		size += len(p.msg.Text) + len(p.msg.Title)
		if len(batch) > 0 && (n.kind == KindWebhook || len(batch) == maxCard || size > maxTogether) {
			break
		}
		batch = append(batch, p)
		n.waiting = n.waiting[1:]
	}
	return batch
}

// run sends what waits until ctx ends.
func (n *Node) run(ctx context.Context) {
	defer close(n.done)
	for {
		batch := n.take()
		if len(batch) == 0 {
			select {
			case <-ctx.Done():
				return
			case <-n.ready:
			}
			continue
		}
		n.deliver(ctx, batch)
		if n.kind != KindWebhook && !sleep(ctx, n.timing.between) {
			return
		}
	}
}

// deliver sends batch and says what became of it.
func (n *Node) deliver(ctx context.Context, batch []*post) {
	list := make([]Message, len(batch))
	for i, p := range batch {
		list[i] = p.msg
	}
	err := n.send(ctx, list)
	if len(batch) > 1 && registry.IsPermanent(err) {
		// Which one it does not take shows when each goes alone.
		for i, p := range batch {
			n.mu.Lock()
			down := n.down
			n.mu.Unlock()
			if i > 0 && down == nil && !sleep(ctx, n.timing.between) {
				down = errStopped
			}
			if down != nil && i > 0 {
				p.result <- down
				continue
			}
			n.deliver(ctx, []*post{p})
		}
		return
	}
	if ctx.Err() != nil && err != nil {
		err = errStopped
	} else {
		n.reporter.Report(n.rt, "sent", err, "not sent")
	}
	n.mu.Lock()
	n.down = nil
	if err != nil && !registry.IsPermanent(err) {
		// What waits behind it would only wait for the same.
		n.down, n.until = err, time.Now().Add(n.timing.pause)
		batch = append(batch, n.waiting...)
		n.waiting = nil
	}
	n.mu.Unlock()
	for _, p := range batch {
		p.result <- err
	}
}

// send sends one message for list, several times if that may help. A message
// can arrive twice that way; an alarm that does not arrive is worse.
func (n *Node) send(ctx context.Context, list []Message) error {
	wait := n.timing.retry
	for try := 1; ; try++ {
		asked, again, err := n.once(ctx, list)
		if err == nil || !again || try == tries || asked > n.timing.maxAsked || ctx.Err() != nil {
			return err
		}
		if !sleep(ctx, max(wait, asked)) {
			return err
		}
		wait *= 2
	}
}

// once sends the request. again says that another try may have more success,
// after the time the server asked for.
func (n *Node) once(ctx context.Context, list []Message) (asked time.Duration, again bool, err error) {
	var body []byte
	switch n.kind {
	case KindTeams:
		body, err = teamsCard(list, n.link, time.Now())
	case KindSlack:
		body, err = slackMessage(list, n.link, time.Now())
	default:
		body, err = plainMessage(list[0], n.link)
	}
	if err != nil {
		return 0, false, registry.Permanent(err)
	}
	transport, err := n.shared.Transport()
	if err != nil {
		return 0, false, err
	}
	login, err := n.shared.Login()
	if err != nil {
		return 0, false, err
	}
	ctx, cancel := context.WithTimeout(ctx, n.timing.request)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.shared.Base.String(), bytes.NewReader(body))
	if err != nil {
		return 0, false, n.withoutAddress(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if err := login.Authorize(ctx, req); err != nil {
		return 0, !httpclient.Refused(err), login.Redact(err)
	}
	// Nobody else gets the message or the address, which is the key to it.
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err == nil {
		var next *http.Request
		if next, err = login.Answer(ctx, req, resp); err != nil || next != nil {
			resp.Body.Close()
			if err == nil {
				resp, err = client.Do(next)
			}
		}
	}
	if err != nil {
		n.shared.Seen(err)
		again = !tlsconfig.Failed(err) && !httpclient.Refused(err) && !errors.Is(err, hostguard.ErrTargetNotReleased)
		return 0, again, n.withoutAddress(login.Redact(err))
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	said := strings.TrimSpace(string(answer))
	status := resp.StatusCode
	if n.kind == KindTeams && status < 300 && strings.Contains(said, "HTTP error 429") {
		status = http.StatusTooManyRequests // hidden in the text
	}
	if status >= 200 && status < 300 {
		return 0, false, nil
	}
	err = fmt.Errorf("the server answered %d %s", status, http.StatusText(status))
	if said != "" && !strings.HasPrefix(said, "<") {
		err = fmt.Errorf("%w: %s", err, base.Quoted(clip(said, 200)))
	}
	switch status {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		return 0, false, registry.Permanent(err)
	case http.StatusTooManyRequests:
		seconds, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
		return time.Duration(seconds) * time.Second, true, err
	}
	return 0, status >= 500 || status == http.StatusRequestTimeout, err
}

// withoutAddress is err as it may stand in a log: whoever knows the address
// of a channel can write to it.
func (n *Node) withoutAddress(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("no answer in time")
	}
	var failed *url.Error
	if errors.As(err, &failed) {
		return failed.Err
	}
	return err
}

func sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// Open implements registry.Opener.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	n.rt = rt
	n.shared.Open(rt)
	base.WarnTarget(registry.WithRuntime(context.Background(), rt), base.URLAddress(n.shared.Base.String()))
	ctx, cancel := context.WithCancel(context.Background())
	n.mu.Lock()
	n.stop = cancel
	n.mu.Unlock()
	go n.run(ctx)
	return nil
}

// Close implements registry.Closeable.
func (n *Node) Close() error {
	n.mu.Lock()
	n.closed = true
	stop := n.stop
	n.mu.Unlock()
	if stop == nil {
		return nil
	}
	stop()
	<-n.done
	n.mu.Lock()
	left := n.waiting
	n.waiting = nil
	n.mu.Unlock()
	for _, p := range left {
		p.result <- errStopped
	}
	n.shared.Close()
	return nil
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.kind = c.String("kind", KindTeams)
	if n.kind != KindTeams && n.kind != KindSlack && n.kind != KindWebhook {
		return fmt.Errorf("notify-channel: unknown kind %q", n.kind)
	}
	// Errors never quote the address.
	address, err := url.Parse(strings.TrimSpace(c.String("url", "")))
	switch {
	case err != nil:
		return errors.New("notify-channel: the address is not valid")
	case address.String() == "":
		return errors.New("notify-channel: the address of the webhook is missing")
	case address.Hostname() == "" || address.Scheme != "https" && address.Scheme != "http":
		return errors.New("notify-channel: the address must start with https:// or http://")
	case address.User != nil:
		return errors.New("notify-channel: the address must be without a login, use a login profile")
	}
	address.Fragment = ""
	n.link = strings.TrimSpace(c.String("link", ""))
	if n.link != "" {
		if u, err := url.Parse(n.link); err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
			return errors.New("notify-channel: the link must start with https:// or http://")
		}
	}
	n.shared = &httpclient.Shared{Base: address, Connection: httpclient.Connection{TLS: c.String("tls", ""), Proxy: c.String("proxy", "")}}
	if n.kind == KindWebhook {
		n.shared.LoginID = c.String("login", "")
	}
	if n.timing == (timing{}) {
		n.timing = usualTiming
	}
	n.done, n.ready = make(chan struct{}), make(chan struct{}, 1)
	return nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("notify-channel", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "notify-channel",
		Type:        "notify-channel",
		Name:        "Notification Channel",
		Description: "Teams, Slack or a webhook for Notify nodes",
		Category:    "config",
		Inputs:      []registry.Port{},
		Outputs:     []registry.Port{},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"kind": {Type: "string", Default: KindTeams, Label: "Kind", Order: 1, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: KindTeams, Label: "Microsoft Teams"}, {Value: KindSlack, Label: "Slack"}, {Value: KindWebhook, Label: "Webhook (JSON)"},
				}},
				"url": {Type: "string", Default: "", Label: "Address of the webhook", Order: 2, Widget: registry.WidgetCredential,
					Description: "Secret: whoever has it can write to the channel"},
				"link": {Type: "string", Default: "", Label: "Link", Placeholder: "https://go-red.example.com/d/line-1", Order: 3, Widget: registry.WidgetText,
					Description: "Below each message, for example to a dashboard"},
				"login": {Type: "string", Default: "", Label: "Login profile", Order: 4, Widget: registry.WidgetNodeSelect, NodeTypes: []string{"http-login"},
					VisibleWhen: &registry.Condition{Property: "kind", Values: []string{KindWebhook}}},
				"tls":   {Type: "string", Default: "", Label: "TLS configuration", Group: "Connection", Order: 5, Widget: registry.WidgetNodeSelect, NodeTypes: []string{"tls-config"}},
				"proxy": {Type: "string", Default: "", Label: "Proxy", Group: "Connection", Order: 6, Widget: registry.WidgetNodeSelect, NodeTypes: []string{"http proxy"}},
			},
			Required: []string{"url"},
		},
		Help: "**Where `notify` nodes send to**, if not to the dashboards. Set it up once and use it in every flow.\n\n" +
			"- **Microsoft Teams**: in the channel, open *Workflows*, choose the template that posts to a channel when a webhook request is received, and copy the address it shows at the end. The old incoming webhooks of Teams were switched off.\n" +
			"- **Slack**: create an app at api.slack.com, turn *Incoming Webhooks* on, add one for the channel and copy its address.\n" +
			"- **Webhook**: any service gets a `POST` with `{\"title\", \"text\", \"level\", \"topic\", \"time\", \"onCall\", \"link\"}` as JSON. For another format use an `http request` node.\n\n" +
			"The address is stored encrypted like a password and never shown in errors.\n\n" +
			"**Many messages at once.** Teams and Slack take about one message a second. What waits meanwhile is sent together, up to 10 in one message.\n\n" +
			"**If the service is down**, each message is tried three times. Then the `notify` node reports an error, and for 30 seconds all messages of this channel fail at once. With the buffer of the `notify` node they are kept and sent later, marked with the time they are from.\n\n" +
			"Teams confirms a message before it posts it. If a workflow was deleted or has no right to post, look at its history in Teams.\n\n" + base.NetworkHelp,
		Icon: "send",
		Tags: []string{"config", "notify", "teams", "slack", "webhook", "chat", "channel", "alert"},
	})
	if err != nil {
		panic(err)
	}
}
