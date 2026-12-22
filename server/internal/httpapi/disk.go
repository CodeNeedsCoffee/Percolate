package httpapi

import "syscall"

func diskSpace(path string) (total, free uint64, ok bool) {
	var s syscall.Statfs_t
	if syscall.Statfs(path, &s) != nil {
		return 0, 0, false
	}
	size := uint64(s.Bsize)
	return s.Blocks * size, s.Bavail * size, true
}
