package msb

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestListBeforeFirstUse(t *testing.T) {
	for _, tt := range []struct {
		options     ListOptions
		out, errOut string
	}{
		{ListOptions{}, "", "No sandboxes found.\n"},
		{ListOptions{Running: true}, "", "No sandboxes found.\n"},
		{ListOptions{Quiet: true}, "", ""},
		{ListOptions{JSON: true}, "[]\n", ""},
		{ListOptions{JSON: true, Quiet: true}, "[]\n", ""},
	} {
		dir := filepath.Join(t.TempDir(), "omv")
		var out, errOut strings.Builder
		if err := New(dir, &errOut).List(context.Background(), tt.options, &out); err != nil {
			t.Fatal(err)
		}
		if out.String() != tt.out || errOut.String() != tt.errOut {
			t.Errorf("%+v: %q, %q", tt.options, out.String(), errOut.String())
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("%+v: created %s", tt.options, dir)
		}
	}
}

// A script stands in for msb, to show what it is run with.
func TestListRunsMsb(t *testing.T) {
	msbPath := filepath.Join(t.TempDir(), "msb")
	if err := os.WriteFile(msbPath, []byte("#!/bin/sh\necho \"$MSB_HOME: $*\"\necho message >&2\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MSB_HOME", "/theirs")
	if err := isolate("/ours"); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		options ListOptions
		want    string
	}{
		{ListOptions{}, "/ours: list\n"},
		{ListOptions{Running: true, Stopped: true, Quiet: true, JSON: true}, "/ours: list --running --stopped --quiet --format json\n"},
	} {
		var out, errOut strings.Builder
		b := New("/unused", &errOut)
		b.msbPath = msbPath
		if err := b.list(context.Background(), tt.options, &out); err != nil {
			t.Fatal(err)
		}
		if out.String() != tt.want || errOut.String() != "message\n" {
			t.Errorf("%q, %q", out.String(), errOut.String())
		}
	}
}
