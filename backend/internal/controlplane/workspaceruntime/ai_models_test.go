package workspaceruntime

import (
	"bytes"
	"encoding/binary"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestModelOutputFramesAreBoundedAndRejectTruncation(t *testing.T) {
	frame := func(data string) []byte {
		header := make([]byte, 8)
		header[0] = 1
		binary.BigEndian.PutUint32(header[4:], uint32(len(data)))
		return append(header, []byte(data)...)
	}
	data, err := readModelOutput(bytes.NewReader(append(frame("first"), frame("second")...)))
	require.NoError(t, err)
	require.Equal(t, "firstsecond", string(data))
	raw := frame("truncated")
	_, err = readModelOutput(bytes.NewReader(raw[:len(raw)-1]))
	require.Error(t, err)
	raw = frame("x")
	binary.BigEndian.PutUint32(raw[4:], 8193)
	_, err = readModelOutput(bytes.NewReader(raw))
	require.Error(t, err)
	raw = frame("x")
	raw[0] = 2
	_, err = readModelOutput(bytes.NewReader(raw))
	require.Error(t, err)
}
