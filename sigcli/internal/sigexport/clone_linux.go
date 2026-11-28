package sigexport

import (
	"os"

	"golang.org/x/sys/unix"
)

// cloneFile makes dst share src's data (a reflink): instant, whatever the
// size. It fails where the filesystem has no reflinks (ext4), and the
// caller copies instead.
func cloneFile(dst, src *os.File) error {
	return unix.IoctlFileClone(int(dst.Fd()), int(src.Fd()))
}
