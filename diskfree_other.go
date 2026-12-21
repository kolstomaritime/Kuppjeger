//go:build !windows

package main

import "syscall"

// diskFree is the space left (bytes) on the disk holding path; -1 if unknown.
func diskFree(path string) int64 {
	var st syscall.Statfs_t
	if syscall.Statfs(path, &st) != nil {
		return -1
	}
	return int64(st.Bavail) * int64(st.Bsize)
}
