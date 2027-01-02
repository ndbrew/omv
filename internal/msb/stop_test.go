package msb

import (
	"context"
	"errors"
	"testing"
	"time"

	m "github.com/superradcompany/microsandbox/sdk/go"
)

func TestAskToStop(t *testing.T) {
	timeout := &m.Error{Kind: m.ErrStopTimeout}
	other := errors.New("other")
	for name, tc := range map[string]struct {
		results []error // of each request
		want    error
	}{
		"stops":            {[]error{nil}, nil},
		"loses a request":  {[]error{timeout, nil}, nil},
		"never stops":      {[]error{timeout, timeout, timeout}, timeout},
		"fails":            {[]error{other}, other},
		"fails once asked": {[]error{timeout, other}, other},
	} {
		asked := 0
		err := askToStop(context.Background(), func(context.Context, time.Duration) error {
			asked++
			return tc.results[asked-1]
		})
		if err != tc.want || asked != len(tc.results) {
			t.Errorf("%s: %v after %d requests, want %v after %d", name, err, asked, tc.want, len(tc.results))
		}
	}
}
