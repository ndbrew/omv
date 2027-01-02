package msb

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	m "github.com/superradcompany/microsandbox/sdk/go"

	"github.com/ndbrew/omv/internal/volume"
)

var _ volume.Backend = (*Backend)(nil)

// Volume describes one of omv's volumes. Before omv has ever run msb there are none, and nothing is
// downloaded.
func (b *Backend) Volume(ctx context.Context, name string) (volume.Info, error) {
	var info volume.Info
	if _, err := os.Stat(b.Home()); errors.Is(err, fs.ErrNotExist) {
		return info, volume.ErrNotFound
	}
	if b.msbPath == "" {
		if err := b.Setup(ctx); err != nil {
			return info, err
		}
	}
	v, err := m.GetVolume(ctx, name)
	if m.IsKind(err, m.ErrVolumeNotFound) {
		return info, volume.ErrNotFound
	}
	if err != nil {
		return info, err
	}
	i, err := v.Info(ctx)
	if err != nil {
		return info, err
	}
	if info.Disk = i.Kind == m.VolumeKindDisk; !info.Disk {
		return info, nil
	}
	if i.DiskFormat != nil {
		info.Format = *i.DiskFormat
	}
	if i.DiskFstype != nil {
		info.Fstype = *i.DiskFstype
	}
	// msb names the file after the format, in the volume's directory.
	info.Image = v.Path()
	if s, err := os.Stat(info.Image); err == nil && s.IsDir() {
		info.Image = filepath.Join(info.Image, "disk."+strings.ToLower(info.Format))
	}
	return info, nil
}

// VolumeUsage returns the bytes a volume's files take up: less than its size for a disk, which is sparse.
func (b *Backend) VolumeUsage(ctx context.Context, name string) (int64, error) {
	v, err := m.GetVolume(ctx, name)
	if err != nil {
		return 0, err
	}
	return diskUsage(v.Path())
}

// diskUsage adds up the blocks allocated to path and everything below it, counting a file with several hard
// links once. Symbolic links are not followed.
func diskUsage(path string) (int64, error) {
	var total int64
	type file struct{ dev, ino uint64 }
	linked := map[file]bool{}
	err := filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if st, ok := info.Sys().(*syscall.Stat_t); ok {
			// A directory has more than one link without being counted twice by this walk.
			if st.Nlink > 1 && !d.IsDir() {
				id := file{uint64(st.Dev), st.Ino}
				if linked[id] {
					return nil
				}
				linked[id] = true
			}
			total += int64(st.Blocks) * 512
		}
		return nil
	})
	return total, err
}
