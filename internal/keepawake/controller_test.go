package keepawake

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestControllerHoldsOneLeaseAcrossWorkAndQueue(t *testing.T) {
	ctx := context.Background()
	var acquired, released int
	controller := Controller{acquire: func(context.Context) (lease, error) {
		acquired++
		return lease{release: func() { released++ }}, nil
	}}

	for _, activity := range []Activity{{Working: 2}, {Working: 1}, {Queued: 1}} {
		want := State{Activity: activity, Active: true}
		if got := controller.Update(ctx, activity); got != want {
			t.Fatalf("Update(%+v) = %+v, want %+v", activity, got, want)
		}
	}
	if acquired != 1 || released != 0 {
		t.Fatalf("overlapping work acquired %d and released %d leases", acquired, released)
	}
	if got := controller.Update(ctx, Activity{}); got != (State{}) || released != 1 {
		t.Fatalf("rest: state %+v, leases released %d", got, released)
	}
	controller.Update(ctx, Activity{Queued: 1})
	controller.Close()
	controller.Close()
	if acquired != 2 || released != 2 {
		t.Fatalf("shutdown acquired %d and released %d leases", acquired, released)
	}
}

func TestControllerRecoversFromBackendFailureAndLostLease(t *testing.T) {
	end := make(chan struct{})
	attempts, releases := 0, 0
	controller := Controller{acquire: func(context.Context) (lease, error) {
		attempts++
		switch attempts {
		case 1, 3:
			return lease{}, errors.New("backend unavailable")
		case 2:
			return lease{release: func() { releases++ }, ended: end}, nil
		default:
			return lease{release: func() { releases++ }}, nil
		}
	}}
	defer controller.Close()
	ctx := context.Background()
	work := Activity{Working: 1}
	for range 2 {
		if got := controller.Update(ctx, work); !got.Unavailable || got.Active || attempts != 1 {
			t.Fatalf("failed acquisition: state %+v, attempts %d", got, attempts)
		}
	}
	controller.retryAt = time.Time{}
	if got := controller.Update(ctx, work); !got.Active || got.Unavailable {
		t.Fatalf("retry: %+v", got)
	}
	close(end)
	if got := controller.Update(ctx, work); !got.Unavailable || got.Active || releases != 1 {
		t.Fatalf("lost lease: state %+v, releases %d", got, releases)
	}
	controller.Update(ctx, Activity{})
	if got := controller.Update(ctx, work); !got.Active || attempts != 4 {
		t.Fatalf("new work: state %+v, attempts %d", got, attempts)
	}
}
