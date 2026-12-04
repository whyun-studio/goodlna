//go:build !windows

package player

import (
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
)

const exeSuffix = ""

func ipcName(seq int64) string {
	return filepath.Join(os.TempDir(), fmt.Sprintf("goodlna-mpv-%d-%d.sock", os.Getpid(), seq))
}

func dialIPC(name string) (io.ReadWriteCloser, error) {
	return net.Dial("unix", name)
}
