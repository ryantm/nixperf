//go:build unix

package profile

import (
	"os"
	"syscall"
)

func exitSignalInfo(ps *os.ProcessState) (signaled bool, sigNum int) {
	if ps == nil {
		return false, 0
	}
	ws, ok := ps.Sys().(syscall.WaitStatus)
	if !ok {
		return false, 0
	}
	if ws.Signaled() {
		return true, int(ws.Signal())
	}
	return false, 0
}
