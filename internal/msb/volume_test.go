package msb

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDiskUsageCountsHardLinksOnce(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "a")
	if err := os.WriteFile(file, make([]byte, 1<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	once, err := diskUsage(dir)
	if err != nil || once < 1<<20 {
		t.Fatalf("%d, %v", once, err)
	}
	if err := os.Link(file, filepath.Join(dir, "b")); err != nil {
		t.Fatal(err)
	}
	// The directory itself may grow, but not by the file's size.
	if twice, err := diskUsage(dir); err != nil || twice >= once+1<<20 {
		t.Errorf("%d, then %d with a hard link, %v", once, twice, err)
	}
}
