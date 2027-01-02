package msb

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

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

// Command stops or starts a VM with omv's msb.
func (b *Backend) Command(verb, vm string) string {
	return "MSB_HOME=" + shellQuote(b.Home()) + " " + shellQuote(b.msbPath) + " " + verb + " " + shellQuote(vm)
}

func shellQuote(s string) string {
	plain := func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-", r)
	}
	if s != "" && strings.IndexFunc(s, func(r rune) bool { return !plain(r) }) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
