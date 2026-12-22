package serialport

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// A pseudo terminal stands in for the hardware, so the real driver runs.
func TestRealDriverOnAPseudoTerminal(t *testing.T) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skip("no pseudo terminals here: ", err)
	}
	defer master.Close()
	require.NoError(t, unix.IoctlSetPointerInt(int(master.Fd()), unix.TIOCSPTLCK, 0))
	number, err := unix.IoctlGetInt(int(master.Fd()), unix.TIOCGPTN)
	require.NoError(t, err)

	n := port(t, map[string]any{"serialport": fmt.Sprintf("/dev/pts/%d", number), "serialbaud": 9600.0, "newline": `\n`})
	messages, status := listen(t, n)
	require.Eventually(t, func() bool { return status() == "connected" }, 5*time.Second, 5*time.Millisecond, "%s", status())
	_, err = master.Write([]byte("in\n"))
	require.NoError(t, err)
	assert.Equal(t, "in\n", next(t, messages))
	require.NoError(t, n.Write(context.Background(), "out"))
	buf := make([]byte, 16)
	count, err := master.Read(buf)
	require.NoError(t, err)
	assert.Equal(t, "out", string(buf[:count]))
	started := time.Now()
	require.NoError(t, n.Close())
	assert.Less(t, time.Since(started), time.Second)
}
