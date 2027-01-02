package armops

import (
	"errors"
	"strings"
)

type FSStat struct {
	Bsize  int64
	Blocks uint64
	Bfree  uint64
	Bavail uint64
}

type StatFSFunc func(path string) (FSStat, error)

func mountDeviceInFS(fs FS, mount string) string {
	raw, err := fs.ReadFile("/proc/mounts")
	if err != nil {
		return ""
	}
	replacer := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if replacer.Replace(fields[1]) == mount {
			return replacer.Replace(fields[0])
		}
	}
	return ""
}

func CollectDiskStatfs(fs FS, statfs StatFSFunc, mount string) (DiskStatus, error) {
	if statfs == nil {
		return DiskStatus{}, errors.New("statfs unavailable")
	}
	st, err := statfs(mount)
	if err != nil {
		return DiskStatus{}, err
	}
	if st.Bsize <= 0 {
		return DiskStatus{}, errors.New("statfs invalid block size")
	}
	bsize := uint64(st.Bsize)
	sizeKiB := int64(st.Blocks * bsize / 1024)
	availKiB := int64(st.Bavail * bsize / 1024)
	usedBlocks := uint64(0)
	if st.Blocks > st.Bfree {
		usedBlocks = st.Blocks - st.Bfree
	}
	usedKiB := int64(usedBlocks * bsize / 1024)
	usePct := 0
	denom := usedKiB + availKiB
	if denom > 0 {
		usePct = int((usedKiB*100 + denom - 1) / denom)
	}
	filesystem := mountDeviceInFS(fs, mount)
	if filesystem == "" {
		filesystem = mount
	}
	return DiskStatus{
		Filesystem: filesystem, SizeKiB: sizeKiB, UsedKiB: usedKiB,
		AvailKiB: availKiB, UsePct: usePct, MountedOn: mount,
	}, nil
}
