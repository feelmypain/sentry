//go:build unix

package agent

import (
	"io/fs"
	"syscall"
)

// extraHardLinks reports whether fi has more than one hard link (nlink > 1),
// which could alias a file outside the confined workspace root.
func extraHardLinks(fi fs.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && st.Nlink > 1
}
