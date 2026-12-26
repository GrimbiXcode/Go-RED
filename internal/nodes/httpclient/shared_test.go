package httpclient

import (
	"context"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestShared_Address(t *testing.T) {
	for text, want := range map[string]string{
		"/orders": "https://erp.example/api/v2/orders", "orders/7": "https://erp.example/api/v2/orders/7", "//orders": "https://erp.example/api/v2/orders",
		"?open=1": "https://erp.example/api/v2?open=1", "": "https://erp.example/api/v2", "/": "https://erp.example/api/v2/",
		"/a b?q=x%2Fy#part":                      "https://erp.example/api/v2/a%20b?q=x%2Fy",
		"https://ERP.example/api/v2/orders":      "https://ERP.example/api/v2/orders",
		"https://erp.example:443/api/v2/x":       "https://erp.example:443/api/v2/x",
		"@evil.example/x":                        "https://erp.example/api/v2/@evil.example/x",
		"/redirect?to=https://evil.example/../x": "https://erp.example/api/v2/redirect?to=https://evil.example/../x",
		// These lead somewhere else.
		"https://evil.example/api/v2/x": "", "http://erp.example/api/v2/x": "", "https://erp.example:8443/api/v2/x": "", "https://erp.example/api/v22": "",
		"https://erp.example/admin": "", "https://a:b@erp.example/api/v2/x": "", "/../admin": "", "/x/%2e%2e/%2E./admin": "", "..%2fadmin": "", `..\admin`: "", "..": "",
	} {
		for _, base := range []string{"https://erp.example/api/v2", "https://erp.example/api/v2/"} {
			u, _ := url.Parse(base)
			got, err := (&Shared{Base: u}).Address(text)
			if want == "" {
				assert.Error(t, err, "%q gave %v", text, got)
				continue
			}
			require.NoError(t, err, text)
			if text == "" || text == "?open=1" { // as entered, with or without the slash
				assert.Contains(t, []string{want, "https://erp.example/api/v2/" + text}, got.String())
				continue
			}
			assert.Equal(t, want, got.String(), text)
		}
	}
	u, _ := url.Parse("http://plc")
	got, err := (&Shared{Base: u}).Address("status")
	require.NoError(t, err)
	assert.Equal(t, "http://plc/status", got.String())
	for _, bad := range []string{"erp.example", "ftp://x", "https://", "https://a:b@x", "https://x?a=b", "https://x#a"} {
		u, err := url.Parse(bad)
		require.NoError(t, err)
		assert.Error(t, CheckBase(u), bad)
	}
}

func send(t *testing.T, s *Shared, outcome Outcome) error {
	t.Helper()
	leave, err := s.Enter(context.Background())
	if err == nil {
		leave(outcome, "refused")
	}
	return err
}

func TestShared_PausesAndTriesAgain(t *testing.T) {
	var news []*PausedError
	s := &Shared{Failures: 3, Pause: 50 * time.Millisecond, Changed: func(p *PausedError) { news = append(news, p) }}
	s.Open(nil)
	for _, outcome := range []Outcome{Down, Down, Answered, Down, Unknown, Down} { // never three in a row
		require.NoError(t, send(t, s, outcome))
	}
	late, err := s.Enter(context.Background()) // under way when the pause begins
	require.NoError(t, err)
	require.NoError(t, send(t, s, Down))
	require.Len(t, news, 1)
	assert.Equal(t, "refused", news[0].Reason)

	var paused *PausedError
	require.ErrorAs(t, send(t, s, Answered), &paused)
	assert.ErrorContains(t, paused, "3 requests in a row have failed")
	until := paused.Until
	late(Down, "late")
	require.ErrorAs(t, send(t, s, Answered), &paused)
	assert.Equal(t, until, paused.Until, "it does not extend the pause")

	time.Sleep(time.Until(until) + time.Millisecond)
	try, err := s.Enter(context.Background())
	require.NoError(t, err)
	assert.Error(t, send(t, s, Answered), "only one tries")
	try(Unknown, "")
	require.NoError(t, send(t, s, Down), "the next one tries, and fails")
	assert.Error(t, send(t, s, Answered), "a new pause")
	assert.Len(t, news, 1, "but nothing new")

	time.Sleep(60 * time.Millisecond)
	require.NoError(t, send(t, s, Answered))
	require.NoError(t, send(t, s, Answered))
	assert.Len(t, news, 2)
	assert.Nil(t, news[1])
}

func TestShared_RequestsAtATime(t *testing.T) {
	s := &Shared{Parallel: 2}
	s.Open(nil)
	first, err := s.Enter(context.Background())
	require.NoError(t, err)
	second, err := s.Enter(context.Background())
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err = s.Enter(ctx)
	assert.ErrorIs(t, err, context.DeadlineExceeded)

	var entered atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		third, err := s.Enter(context.Background())
		entered.Store(true)
		assert.NoError(t, err)
		third(Answered, "")
	}()
	time.Sleep(10 * time.Millisecond)
	assert.False(t, entered.Load())
	first(Answered, "")
	<-done
	second(Answered, "")
}
