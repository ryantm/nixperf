//go:build !unix

package profile

import "os"

func exitSignalInfo(ps *os.ProcessState) (signaled bool, sigNum int) {
	return false, 0
}
