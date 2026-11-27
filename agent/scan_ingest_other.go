//go:build !unix

package agent

import "io/fs"

func extraHardLinks(fs.FileInfo) bool { return false }
