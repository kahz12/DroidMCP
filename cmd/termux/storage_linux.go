//go:build linux

package main

import (
	"fmt"
	"syscall"
)

// statStorage fills a storageEntry from statfs(2). Available is the space an
// unprivileged process can use (f_bavail). Used is measured against all free
// blocks (f_bfree), which include the ones reserved for root, so reserved space
// counts as neither used nor available and the two do not add up to the total.
func statStorage(path string) storageEntry {
	entry := storageEntry{Path: path}
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		entry.Error = fmt.Sprintf("statfs %s: %v", path, err)
		return entry
	}
	bsize := uint64(st.Bsize)
	total := st.Blocks * bsize
	entry.TotalBytes = total
	entry.UsedBytes = total - st.Bfree*bsize
	entry.AvailableBytes = st.Bavail * bsize
	if total > 0 {
		entry.UsedPercent = float64(entry.UsedBytes) / float64(total) * 100
	}
	return entry
}
