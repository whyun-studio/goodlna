package player

import (
	"fmt"
	"io"
	"os"
)

const exeSuffix = ".exe"

func ipcName(seq int64) string {
	return fmt.Sprintf(`\\.\pipe\goodlna-mpv-%d-%d`, os.Getpid(), seq)
}

// dialIPC opens the client end of mpv's named pipe. A plain synchronous handle
// is fine because only one goroutine ever touches it.
func dialIPC(name string) (io.ReadWriteCloser, error) {
	return os.OpenFile(name, os.O_RDWR, 0)
}
