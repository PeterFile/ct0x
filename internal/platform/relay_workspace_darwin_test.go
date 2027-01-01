package platform

import (
	"errors"
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

func TestRelayWorkspaceDarwinWriter(t *testing.T) {
	w, out := relayTestStepFiles(t, relayWorkService(t), "data.csv", "draft.md", []byte("a,1"))
	relayFSCheck(t, w.Check())
	writer, err := os.OpenFile(out, os.O_WRONLY|unix.O_NOFOLLOW|unix.O_EXLOCK|unix.O_NONBLOCK, 0)
	relayFSCheck(t, err)
	_, err = writer.WriteString("审校")
	relayFSCheck(t, errors.Join(err, writer.Sync(), writer.Close()))
	data, err := w.Collect()
	relayFSCheck(t, err)
	if string(data) != "审校" {
		t.Fatal("collected different bytes")
	}
}
