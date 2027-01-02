package msb

import (
	"context"
	"time"

	m "github.com/superradcompany/microsandbox/sdk/go"
)

// A VM gets stopRequests requests to shut down, each waited stopWait for.
const (
	stopRequests = 3
	stopWait     = 10 * time.Second
)

// askToStop calls stop, which asks the VM to shut down and waits, until it does or the requests run out. msb
// asks the guest once per call, and a request made while the guest is still booting has been seen to have no
// effect (#61); a second one then stops it. Presumably the guest's init lost the first. Asking again while a
// guest shuts down does no harm.
func askToStop(ctx context.Context, stop func(context.Context, time.Duration) error) error {
	var err error
	for range stopRequests {
		if err = stop(ctx, stopWait); !m.IsKind(err, m.ErrStopTimeout) {
			break
		}
	}
	return err
}
