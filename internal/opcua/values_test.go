package opcua

import (
	"crypto/x509"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gopcua/opcua/ua"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/appcert"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
)

func TestParseAddress(t *testing.T) {
	namespaces := []string{"http://opcfoundation.org/UA/", "urn:server", "http://example.com/a;b"}
	for text, want := range map[string]string{
		"i=2258":                           "i=2258",
		" ns=2;s=Line1.Speed ":             "ns=2;s=Line1.Speed",
		"ns=2;s=a;b=c":                     "ns=2;s=a;b=c",
		`ns=2;s="DB".x[1]`:                 `ns=2;s="DB".x[1]`,
		"nsu=urn:server;i=7":               "ns=1;i=7",
		"nsu=http://example.com/a%3Bb;s=x": "ns=2;s=x",
	} {
		a, err := ParseAddress(text)
		require.NoError(t, err, text)
		id, err := a.resolve(namespaces)
		require.NoError(t, err, text)
		assert.Equal(t, want, id.String(), text)
		again, err := ParseAddress(a.String())
		require.NoError(t, err)
		assert.Equal(t, a, again)
		back, err := addressOf(id, namespaces).resolve(namespaces)
		require.NoError(t, err)
		assert.Equal(t, want, back.String())
	}
	for _, text := range []string{"", "Speed", "ns=2", "ns=2;Speed", "ns=x;s=a", "ns=70000;s=a", "s=", "i=x", "nsu=;s=a", "nsu=urn:a", "nsu=urn:a;ns=2;s=a", "svr=1;i=2"} {
		_, err := ParseAddress(text)
		assert.Error(t, err, text)
	}
	a, _ := ParseAddress("nsu=urn:other;s=a")
	_, err := a.resolve(namespaces)
	assert.EqualError(t, err, `the server has no namespace "urn:other"`)
}

func TestFromVariant(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, c := range []struct{ in, want any }{
		{true, true}, {int8(-3), -3.0}, {uint32(7), 7.0}, {int64(1 << 60), int64(1 << 60)}, {uint64(math.MaxUint64), uint64(math.MaxUint64)},
		{float32(0.1), 0.1}, {math.NaN(), nil}, {math.Inf(1), nil}, {"a", "a"}, {[]byte{1}, []byte{1}}, {ua.ByteArray{1, 2}, []byte{1, 2}}, {now, now},
		{ua.NewLocalizedText("Halle"), "Halle"}, {&ua.QualifiedName{Name: "q"}, "q"}, {ua.NewStringNodeID(1, "x"), "nsu=urn:a;s=x"},
		{ua.StatusBadTimeout, "BadTimeout"}, {[]int32{1, 2}, []any{1.0, 2.0}}, {[][]int32{{1}, {2}}, []any{[]any{1.0}, []any{2.0}}},
		{[]string{}, []any{}},
		{ua.NewExtensionObject(&ua.Range{Low: 1, High: 2}), map[string]any{"Low": 1.0, "High": 2.0}},
	} {
		assert.Equal(t, c.want, fromVariant(ua.MustVariant(c.in), []string{"", "urn:a"}), "%T %v", c.in, c.in)
	}
	assert.Nil(t, fromVariant(nil, nil))
}

func TestToVariant(t *testing.T) {
	one := func(id ua.TypeID) kind { return kind{id, -1} }
	for _, c := range []struct {
		kind  kind
		in    any
		want  any
		error string
	}{
		{kind: one(ua.TypeIDBoolean), in: 1.0, want: true},
		{kind: one(ua.TypeIDBoolean), in: "on", error: "needs true or false"},
		{kind: one(ua.TypeIDByte), in: 255.0, want: byte(255)},
		{kind: one(ua.TypeIDByte), in: 256.0, error: "256 does not fit into Byte"},
		{kind: one(ua.TypeIDUint16), in: -1.0, error: "-1 does not fit into UInt16"},
		{kind: one(ua.TypeIDInt32), in: "12", want: int32(12)},
		{kind: one(ua.TypeIDInt32), in: 1.5, error: "needs a whole number"},
		{kind: one(ua.TypeIDInt64), in: "1152921504606846977", want: int64(1<<60 + 1)},
		{kind: one(ua.TypeIDFloat), in: 0.1, want: float32(0.1)},
		{kind: one(ua.TypeIDFloat), in: 1e300, error: "1e+300 does not fit into Float"},
		{kind: one(ua.TypeIDDouble), in: math.NaN(), error: "needs a number"},
		{kind: one(ua.TypeIDDouble), in: []any{1.0}, error: "takes one value, not an array"},
		{kind: one(ua.TypeIDString), in: 1.0, error: "needs a text"},
		{kind: one(ua.TypeIDByteString), in: []byte{1}, want: []byte{1}},
		{kind: one(ua.TypeIDDateTime), in: 1000.0, want: time.Unix(1, 0).UTC()},
		{kind: one(ua.TypeIDDateTime), in: "yesterday", error: "needs a time: a date, a text like 2026-01-31T12:00:00Z, or ms since 1970"},
		{kind: one(ua.TypeIDGUID), in: "x", error: "needs a UUID"},
		{kind: one(ua.TypeIDExtensionObject), in: map[string]any{}, error: "values of this type (Structure) cannot be written"},
		{kind: one(ua.TypeIDDouble), in: nil, error: "there is no value"},
		{kind: kind{ua.TypeIDDouble, 1}, in: []any{1.0, "2"}, want: []float64{1, 2}},
		{kind: kind{ua.TypeIDDouble, 1}, in: []any{}, want: []float64{}},
		{kind: kind{ua.TypeIDDouble, 1}, in: 1.0, error: "needs an array"},
		{kind: kind{ua.TypeIDInt16, 1}, in: []any{1.0, 1e9}, error: "item 1: 1000000000 does not fit into Int16"},
		{kind: kind{ua.TypeIDInt16, 2}, in: []any{[]any{1.0}, []any{2.0}}, want: [][]int16{{1}, {2}}},
		{kind: kind{ua.TypeIDInt16, 2}, in: []any{1.0, []any{2.0}}, error: "item 1: values and arrays are mixed"},
		{kind: kind{ua.TypeIDByte, 1}, in: []any{1.0, 2.0}, want: ua.ByteArray{1, 2}},
		{kind: kind{ua.TypeIDByte, 1}, in: []byte{1, 2}, want: ua.ByteArray{1, 2}},
		{kind: kind{ua.TypeIDInt16, -2}, in: 4.0, want: int16(4)},
	} {
		v, err := toVariant(c.kind, c.in, nil)
		if c.error != "" {
			assert.EqualError(t, err, c.error)
			continue
		}
		if assert.NoError(t, err, "%v", c) {
			assert.Equal(t, c.want, v.Value())
		}
	}
}

func endpoint(mode ua.MessageSecurityMode, policy string, logins ...ua.UserTokenType) *ua.EndpointDescription {
	e := &ua.EndpointDescription{SecurityMode: mode, SecurityPolicyURI: policyPrefix + policy}
	for _, l := range logins {
		e.UserIdentityTokens = append(e.UserIdentityTokens, &ua.UserTokenPolicy{TokenType: l})
	}
	return e
}

func TestChoose(t *testing.T) {
	anonymous, user := ua.UserTokenTypeAnonymous, ua.UserTokenTypeUserName
	const encrypt = ua.MessageSecurityModeSignAndEncrypt
	offers := []*ua.EndpointDescription{
		endpoint(ua.MessageSecurityModeNone, "None", anonymous),
		endpoint(encrypt, "Basic256", user),
		endpoint(encrypt, "Basic256Sha256", anonymous, user),
		endpoint(encrypt, "Aes256_Sha256_RsaPss", anonymous),
		endpoint(ua.MessageSecurityModeSign, "Basic256Sha256", user),
	}
	pick := func(mode, policy, login string) string {
		e, err := choose(offers, mode, policy, login)
		if err != nil {
			assert.True(t, Lasting(err))
			return err.Error()
		}
		return offerOf(e).String()
	}
	assert.Equal(t, "encrypted with Aes256Sha256RsaPss", pick(ModeEncrypt, PolicyBest, LoginNone), "the best")
	assert.Equal(t, "encrypted with Basic256Sha256", pick(ModeEncrypt, PolicyBest, LoginUser), "the best that takes the login")
	assert.Equal(t, "encrypted with Basic256", pick(ModeEncrypt, "Basic256", LoginUser), "an old one only when asked")
	assert.Equal(t, "no security", pick(ModeNone, PolicyBest, LoginNone))
	assert.Contains(t, pick(ModeNone, PolicyBest, LoginUser), "it accepts: none")
	assert.Contains(t, pick(ModeSign, "Aes256Sha256RsaPss", LoginUser), "does not offer the security that is set; it offers: no security, encrypted with Basic256,")

	offers = []*ua.EndpointDescription{endpoint(encrypt, "Basic256", user)}
	assert.Contains(t, pick(ModeEncrypt, PolicyBest, LoginUser), "does not offer", "never an old one by itself")
	offers = []*ua.EndpointDescription{{TransportProfileURI: "https"}, nil}
	assert.Equal(t, "the server offers no connection that Go-RED can use", pick(ModeNone, PolicyBest, LoginNone))
}

// Without security for the messages, the password at least is encrypted when
// the server offers it.
func TestPasswordIsEncryptedIfPossible(t *testing.T) {
	e := endpoint(ua.MessageSecurityModeNone, "None", ua.UserTokenTypeUserName, ua.UserTokenTypeUserName)
	e.UserIdentityTokens[0].PolicyID = "clear"
	e.UserIdentityTokens[1].PolicyID, e.UserIdentityTokens[1].SecurityPolicyURI = "safe", policyPrefix+"Basic256Sha256"
	got, err := choose([]*ua.EndpointDescription{e}, ModeNone, PolicyBest, LoginUser)
	require.NoError(t, err)
	assert.Equal(t, "safe", got.UserIdentityTokens[0].PolicyID)
	assert.Equal(t, "clear", e.UserIdentityTokens[0].PolicyID, "the answer of the server stays as it is")
}

func TestTrust(t *testing.T) {
	authority := nodetest.NewAuthority(t, time.Time{})
	issued := authority.Issue(t, "plc", time.Time{}).Pair.Certificate[0]
	over := authority.Issue(t, "plc", time.Now().Add(-time.Hour)).Pair.Certificate[0]
	roots := func() (*x509.CertPool, error) { return authority.Pool(), nil }
	var untrusted *UntrustedError
	const host = "127.0.0.1"

	assert.NoError(t, Trust{Any: true}.check(nil, host))
	assert.ErrorAs(t, Trust{}.check(issued, host), &untrusted)
	assert.NoError(t, Trust{Fingerprints: []string{appcert.Fingerprint(issued)}}.check(issued, "elsewhere"))
	assert.NoError(t, Trust{Fingerprints: []string{appcert.Fingerprint(over)}}.check(over, host), "accepted by hand")
	assert.ErrorAs(t, Trust{Fingerprints: []string{appcert.Fingerprint(over)}}.check(issued, host), &untrusted)

	assert.NoError(t, Trust{Roots: roots}.check(issued, host))
	assert.ErrorAs(t, Trust{Roots: roots}.check(over, host), &untrusted)
	err := Trust{Roots: roots}.check(issued, "10.0.0.7")
	assert.ErrorAs(t, err, &untrusted, "that of another machine of the same authority")
	assert.ErrorContains(t, err, "not for 10.0.0.7")
	other := nodetest.NewAuthority(t, time.Time{}).Issue(t, "plc", time.Time{}).Pair.Certificate[0]
	assert.ErrorAs(t, Trust{Roots: roots}.check(other, host), &untrusted)
	broken := errors.New("no file")
	assert.ErrorIs(t, Trust{Roots: func() (*x509.CertPool, error) { return nil, broken }}.check(issued, host), broken)
	assert.Error(t, Trust{}.check([]byte("x"), host))
}

func TestParseFingerprint(t *testing.T) {
	want := strings.TrimSuffix(strings.Repeat("AB:", 32), ":")
	for _, text := range []string{want, strings.Repeat("ab", 32), " " + strings.ReplaceAll(want, ":", " ") + "\n"} {
		got, err := ParseFingerprint(text)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
	for _, text := range []string{"", "AB:12", strings.Repeat("ab", 20), strings.Repeat("xy", 32)} {
		_, err := ParseFingerprint(text)
		assert.Error(t, err, text)
	}
}

func TestStatus(t *testing.T) {
	assert.Equal(t, "Good", Status(0).Name())
	assert.Equal(t, "uncertain", Status(0x40000000).Quality())
	assert.True(t, Status(0x40000000).Good())
	bad := Status(uint32(ua.StatusBadNodeIDUnknown) | 0x480) // with flags
	assert.Equal(t, "BadNodeIdUnknown", bad.Name())
	assert.Equal(t, "the server has no node with this ID (BadNodeIdUnknown)", bad.Error())
	assert.True(t, Status(0x480).overflow())
	assert.False(t, Status(0x400).overflow())
}

func TestNaturalOrder(t *testing.T) {
	names := []string{"Line 10", "line 2", "Line 1", "Axis", "Line", "Line 02"}
	slices.SortStableFunc(names, natural)
	assert.Equal(t, []string{"Axis", "Line", "Line 1", "Line 02", "line 2", "Line 10"}, names)
}
