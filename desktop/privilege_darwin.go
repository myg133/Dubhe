package desktop

import "os"

func init() {
	elevationProbe = func() bool { return os.Geteuid() == 0 }
}
