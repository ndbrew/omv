package volume

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// ext4Size returns the size in bytes of the ext4 filesystem in a disk image, as its superblock says.
func ext4Size(r io.ReaderAt) (int64, error) {
	sb := make([]byte, 1024)
	if _, err := r.ReadAt(sb, 1024); err != nil {
		return 0, fmt.Errorf("read the superblock: %w", err)
	}
	le := binary.LittleEndian
	logBlock := le.Uint32(sb[0x18:])
	if le.Uint16(sb[0x38:]) != 0xef53 || logBlock > 6 {
		return 0, errors.New("no ext4 filesystem in it")
	}
	blocks := uint64(le.Uint32(sb[0x04:]))
	const incompat64bit = 0x80
	if le.Uint32(sb[0x60:])&incompat64bit != 0 {
		blocks |= uint64(le.Uint32(sb[0x150:])) << 32
	}
	size := uint64(1024) << logBlock
	if blocks > uint64(maxSize)/size {
		return 0, errors.New("no ext4 filesystem in it")
	}
	return int64(blocks * size), nil
}
