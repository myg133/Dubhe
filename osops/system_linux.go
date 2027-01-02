package osops

import "syscall"

func statFSUnix(path string) (FSStat, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return FSStat{}, err
	}
	return FSStat{Bsize: int64(st.Bsize), Blocks: uint64(st.Blocks), Bfree: uint64(st.Bfree), Bavail: uint64(st.Bavail)}, nil
}

func init() {
	defaultSystemFactory = func() System {
		return NewLocalSystem(OSFS{}, &DBusSystemd{}, statFSUnix)
	}
}
