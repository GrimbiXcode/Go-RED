package base

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDelimiter(t *testing.T) {
	for text, want := range map[string]string{
		"": "", ";": ";", `\r\n`: "\r\n", `\t`: "\t", `\x03`: "\x03", `\xFF`: "\xff", `\0`: "\x00",
		`\\n`: `\n`, `\d`: `\d`, `a\`: `a\`, "→\n": "→\n", `\x02a\x03`: "\x02a\x03",
	} {
		got, err := Delimiter(text)
		require.NoError(t, err, text)
		assert.Equal(t, []byte(want), got, text)

		again, err := Delimiter(DelimiterText(got))
		require.NoError(t, err, text)
		assert.Equal(t, got, again, text)
	}
	for _, text := range []string{`\x`, `\x1`, `\xzz`, `\x+1`} {
		_, err := Delimiter(text)
		assert.Error(t, err, text)
	}
	assert.Equal(t, `\x02→\r\n\xff`, DelimiterText([]byte("\x02→\r\n\xff")))
}
