package notifychannel

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// service answers with what answer says and keeps what it got.
type service struct {
	*httptest.Server
	mu     sync.Mutex
	bodies []string
	answer func(count int, body string, w http.ResponseWriter)
}

func newService(t *testing.T, answer func(int, string, http.ResponseWriter)) *service {
	s := &service{answer: answer}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.bodies = append(s.bodies, string(body))
		count := len(s.bodies)
		s.mu.Unlock()
		if s.answer != nil {
			s.answer(count, string(body), w)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *service) got() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.bodies...)
}

func open(t *testing.T, config map[string]any, timing timing) *Node {
	n := &Node{timing: timing}
	require.NoError(t, n.SetConfig(config))
	require.NoError(t, n.Open(registry.NewNodeRuntime(registry.RuntimeOptions{})))
	t.Cleanup(func() { _ = n.Close() })
	return n
}

var quick = timing{request: time.Second, retry: time.Millisecond, maxAsked: 3 * time.Second, pause: 100 * time.Millisecond, between: 20 * time.Millisecond}

func sendNow(n *Node, m Message) error {
	wait, err := n.Post(context.Background(), m)
	if err != nil {
		return err
	}
	return wait()
}

func TestFormats(t *testing.T) {
	now := time.Now()
	list := []Message{
		{Title: "Oven <1>", Text: "231 °C & rising\n[here](http://evil)", Level: "alarm", Time: now, OnCall: &Contact{Name: "Ada", Phone: "+41 1"}},
		{Text: "door <!channel>", Level: "info", Time: now.Add(-3 * time.Hour)},
	}
	raw, err := teamsCard(list, "https://go-red.example.com/d/1", now)
	require.NoError(t, err)
	var card struct {
		Type        string
		Attachments []struct {
			ContentType string
			Content     struct {
				Type, Version string
				Body          []struct {
					Type      string
					Separator bool
					Inlines   []struct{ Text, Color, Weight string }
				}
				Actions []struct{ Type, URL string }
			}
		}
	}
	require.NoError(t, json.Unmarshal(raw, &card))
	require.Len(t, card.Attachments, 1)
	assert.Equal(t, "message", card.Type)
	assert.Equal(t, "application/vnd.microsoft.card.adaptive", card.Attachments[0].ContentType)
	content := card.Attachments[0].Content
	var texts []string
	for _, b := range content.Body {
		assert.Equal(t, "RichTextBlock", b.Type, "nothing in a text is a link or a format")
		texts = append(texts, b.Inlines[0].Text)
	}
	require.Len(t, texts, 6)
	assert.Equal(t, []string{"Oven <1>", "231 °C & rising", "[here](http://evil)", "On call: Ada, +41 1", "door <!channel>"}, texts[:5])
	assert.Contains(t, texts[5], "Sent late, from 20")
	assert.Equal(t, "Attention", content.Body[0].Inlines[0].Color)
	assert.True(t, content.Body[4].Separator)
	assert.Equal(t, "https://go-red.example.com/d/1", content.Actions[0].URL)

	raw, err = slackMessage(list, "https://go-red.example.com/d/1?a=1&b=2", now)
	require.NoError(t, err)
	var slack struct {
		Text   string
		Blocks []struct {
			Type string
			Text struct{ Type, Text string }
		}
	}
	require.NoError(t, json.Unmarshal(raw, &slack))
	assert.Equal(t, "🔴 Oven &lt;1&gt;: 231 °C &amp; rising\n[here](http://evil)\ndoor &lt;!channel&gt;", slack.Text)
	var kinds []string
	for _, b := range slack.Blocks {
		kinds = append(kinds, b.Type+" "+b.Text.Type)
	}
	assert.Equal(t, []string{"header plain_text", "section plain_text", "divider ", "section plain_text", "section mrkdwn"}, kinds)
	assert.Equal(t, "<https://go-red.example.com/d/1?a=1&amp;b=2|Open>", slack.Blocks[4].Text.Text)

	raw, err = plainMessage(Message{Title: "Oven", Text: "hot", Level: "alarm", Topic: "o1", Time: time.UnixMilli(0), OnCall: &Contact{Name: "Ada", Email: "a@example.org"}}, "")
	require.NoError(t, err)
	assert.JSONEq(t, `{"title":"Oven","text":"hot","level":"alarm","topic":"o1","time":"1970-01-01T00:00:00.000Z","onCall":{"name":"Ada","email":"a@example.org"}}`, string(raw))
}

func TestLongTextsFitIntoACard(t *testing.T) {
	long := strings.Repeat("ü\"", 5000)
	n := &Node{kind: KindTeams}
	for range 20 {
		n.waiting = append(n.waiting, &post{msg: Message{Title: long[:200], Text: clip(long, maxText), Time: time.Now()}})
	}
	for batch := n.take(); len(batch) > 0; batch = n.take() {
		var list []Message
		for _, p := range batch {
			list = append(list, p.msg)
		}
		raw, err := teamsCard(list, "", time.Now())
		require.NoError(t, err)
		assert.Less(t, len(raw), 28<<10)
	}
}

// What waits is sent together and in order; a webhook gets each for itself.
func TestMessagesThatWaitAreSentTogether(t *testing.T) {
	for _, c := range []struct {
		kind     string
		requests int
	}{{KindSlack, 2}, {KindWebhook, 5}} {
		first := make(chan struct{})
		s := newService(t, func(count int, _ string, _ http.ResponseWriter) {
			if count == 1 {
				<-first
			}
		})
		n := open(t, map[string]any{"kind": c.kind, "url": s.URL + "/T0/secret"}, quick)
		var waits []func() error
		for i := range 5 {
			wait, err := n.Post(context.Background(), Message{Text: fmt.Sprint("message ", i), Time: time.Now()})
			require.NoError(t, err)
			waits = append(waits, wait)
			if i == 0 {
				require.Eventually(t, func() bool { return len(s.got()) == 1 }, time.Second, time.Millisecond)
			}
		}
		close(first)
		for _, wait := range waits {
			require.NoError(t, wait())
		}
		bodies := s.got()
		assert.Len(t, bodies, c.requests, c.kind)
		all := strings.Join(bodies, "")
		for i := 1; i < 5; i++ {
			assert.Less(t, strings.Index(all, fmt.Sprint("message ", i-1)), strings.Index(all, fmt.Sprint("message ", i)))
		}
	}
}

func TestTriesAgain(t *testing.T) {
	s := newService(t, func(count int, _ string, w http.ResponseWriter) {
		switch count {
		case 1:
			w.WriteHeader(http.StatusServiceUnavailable)
		case 2:
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
		}
	})
	n := open(t, map[string]any{"kind": KindSlack, "url": s.URL}, quick)
	start := time.Now()
	require.NoError(t, sendNow(n, Message{Text: "x", Time: start}))
	assert.GreaterOrEqual(t, time.Since(start), time.Second, "it waits as long as Slack asks")
	assert.Len(t, s.got(), 3)
}

func TestTeamsHidesThatItIsBusy(t *testing.T) {
	s := newService(t, func(count int, _ string, w http.ResponseWriter) {
		if count == 1 {
			_, _ = io.WriteString(w, "Webhook message delivery failed with error: Microsoft Teams endpoint returned HTTP error 429")
		}
	})
	n := open(t, map[string]any{"url": s.URL}, quick)
	require.NoError(t, sendNow(n, Message{Text: "x", Time: time.Now()}))
	assert.Len(t, s.got(), 2)
}

func TestAChannelThatIsAwayPauses(t *testing.T) {
	var mu sync.Mutex
	away := true
	s := newService(t, func(_ int, _ string, w http.ResponseWriter) {
		mu.Lock()
		defer mu.Unlock()
		if away {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, "no_service")
		}
	})
	n := open(t, map[string]any{"kind": KindSlack, "url": s.URL + "/T0/secret"}, quick)
	err := sendNow(n, Message{Text: "x", Time: time.Now()})
	require.ErrorContains(t, err, "404 Not Found: \"no_service\"")
	assert.False(t, registry.IsPermanent(err), "somebody can repair the channel")
	err = sendNow(n, Message{Text: "y", Time: time.Now()})
	require.ErrorContains(t, err, "not sent, the next try is at")
	assert.Len(t, s.got(), 1)
	mu.Lock()
	away = false
	mu.Unlock()
	require.Eventually(t, func() bool { return sendNow(n, Message{Text: "z", Time: time.Now()}) == nil }, 2*time.Second, 20*time.Millisecond)
}

// One message the service does not take does not take the others with it.
func TestABadMessageFailsAlone(t *testing.T) {
	first := make(chan struct{})
	s := newService(t, func(count int, body string, w http.ResponseWriter) {
		if count == 1 {
			<-first
		}
		if strings.Contains(body, "bad") {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, "invalid_payload")
		}
	})
	n := open(t, map[string]any{"kind": KindSlack, "url": s.URL}, quick)
	var waits []func() error
	for i, text := range []string{"first", "good 1", "bad", "good 2"} {
		wait, err := n.Post(context.Background(), Message{Text: text, Time: time.Now()})
		require.NoError(t, err)
		waits = append(waits, wait)
		if i == 0 {
			require.Eventually(t, func() bool { return len(s.got()) == 1 }, time.Second, time.Millisecond)
		}
	}
	close(first)
	require.NoError(t, waits[0]())
	require.NoError(t, waits[1]())
	assert.True(t, registry.IsPermanent(waits[2]()))
	require.NoError(t, waits[3]())
}

func TestTheAddressStaysSecret(t *testing.T) {
	s := newService(t, nil)
	address := s.URL + "/T0/secret?sig=secret"
	s.Close()
	n := open(t, map[string]any{"kind": KindSlack, "url": address}, quick)
	err := sendNow(n, Message{Text: "x", Time: time.Now()})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "secret")
	// Nor does it follow the service elsewhere.
	other := newService(t, nil)
	redirect := newService(t, func(_ int, _ string, w http.ResponseWriter) {
		w.Header().Set("Location", other.URL)
		w.WriteHeader(http.StatusTemporaryRedirect)
	})
	n = open(t, map[string]any{"kind": KindSlack, "url": redirect.URL}, quick)
	require.ErrorContains(t, sendNow(n, Message{Text: "x", Time: time.Now()}), "307")
	assert.Empty(t, other.got())
	for _, url := range []string{"", "secret", "ftp://x/secret", "https://ada:secret@x/", "http://[secret"} {
		err := (&Node{}).SetConfig(map[string]any{"url": url})
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "secret")
	}
}
