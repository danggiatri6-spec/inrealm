package world

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakeRuntimeIdleStore struct {
	candidates []RuntimeIdleCandidate
	listErr    error
	sleepErr   error
	listCalls  int
	sleepCalls int
	grace      time.Duration
}

func (s *fakeRuntimeIdleStore) ListRuntimeIdleCandidates(_ context.Context, grace time.Duration, limit int) ([]RuntimeIdleCandidate, error) {
	s.listCalls++
	s.grace = grace
	if s.listErr != nil {
		return nil, s.listErr
	}
	if limit < len(s.candidates) {
		return append([]RuntimeIdleCandidate(nil), s.candidates[:limit]...), nil
	}
	return append([]RuntimeIdleCandidate(nil), s.candidates...), nil
}

func (s *fakeRuntimeIdleStore) CompleteRuntimeSleep(_ context.Context, _ RuntimeLease, grace time.Duration) error {
	s.sleepCalls++
	s.grace = grace
	return s.sleepErr
}

type fakeRuntimeDrainDriver struct {
	drainErr  error
	resumeErr error
	drained   []RuntimeLease
	resumed   []string
}

func (d *fakeRuntimeDrainDriver) DrainAndCheckpoint(_ context.Context, lease RuntimeLease) error {
	d.drained = append(d.drained, lease)
	return d.drainErr
}

func (d *fakeRuntimeDrainDriver) Resume(_ context.Context, instanceID string) error {
	d.resumed = append(d.resumed, instanceID)
	return d.resumeErr
}

func TestValidateRuntimeSleepOptions(t *testing.T) {
	for _, tc := range []struct {
		name      string
		grace     time.Duration
		batchSize int
		wantErr   bool
	}{
		{name: "valid", grace: 2 * time.Minute, batchSize: 50},
		{name: "grace too short", grace: time.Second, batchSize: 50, wantErr: true},
		{name: "grace too long", grace: 25 * time.Hour, batchSize: 50, wantErr: true},
		{name: "empty batch", grace: 2 * time.Minute, batchSize: 0, wantErr: true},
		{name: "oversized batch", grace: 2 * time.Minute, batchSize: maxRuntimeSleepBatch + 1, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateRuntimeSleepOptions(tc.grace, tc.batchSize)
			if (err != nil) != tc.wantErr {
				t.Fatalf("validateRuntimeSleepOptions() error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestRuntimeLifecycleSweepDrainsAndSleepsCandidates(t *testing.T) {
	lease := RuntimeLease{InstanceID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", OwnerID: "worker-a", Epoch: 7}
	store := &fakeRuntimeIdleStore{candidates: []RuntimeIdleCandidate{{Lease: lease}}}
	driver := &fakeRuntimeDrainDriver{}
	manager := RuntimeLifecycleManager{Store: store, Driver: driver, Grace: 2 * time.Minute, BatchSize: 20}

	if err := manager.SweepOnce(context.Background()); err != nil {
		t.Fatalf("SweepOnce() error = %v", err)
	}
	if store.listCalls != 1 || store.sleepCalls != 1 {
		t.Fatalf("store calls = list:%d sleep:%d, want 1 each", store.listCalls, store.sleepCalls)
	}
	if len(driver.drained) != 1 || driver.drained[0] != lease {
		t.Fatalf("drained leases = %#v, want %#v", driver.drained, lease)
	}
	if len(driver.resumed) != 0 {
		t.Fatalf("unexpected resume calls: %#v", driver.resumed)
	}
}

func TestRuntimeLifecycleSweepResumesWhenUserReentersDuringDrain(t *testing.T) {
	lease := RuntimeLease{InstanceID: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb", OwnerID: "worker-b", Epoch: 3}
	store := &fakeRuntimeIdleStore{
		candidates: []RuntimeIdleCandidate{{Lease: lease}},
		sleepErr:   ErrRuntimeInstanceActive,
	}
	driver := &fakeRuntimeDrainDriver{}
	manager := RuntimeLifecycleManager{Store: store, Driver: driver, Grace: 2 * time.Minute, BatchSize: 10}

	if err := manager.SweepOnce(context.Background()); err != nil {
		t.Fatalf("SweepOnce() should recover a reactivated instance, got %v", err)
	}
	if len(driver.drained) != 1 || len(driver.resumed) != 1 || driver.resumed[0] != lease.InstanceID {
		t.Fatalf("unexpected driver calls: drained=%d resumed=%v", len(driver.drained), driver.resumed)
	}
}

func TestRuntimeLifecycleSweepDoesNotResumeFencedWorker(t *testing.T) {
	lease := RuntimeLease{InstanceID: "cccccccc-cccc-4ccc-8ccc-cccccccccccc", OwnerID: "worker-c", Epoch: 4}
	store := &fakeRuntimeIdleStore{
		candidates: []RuntimeIdleCandidate{{Lease: lease}},
		sleepErr:   ErrRuntimeLeaseLost,
	}
	driver := &fakeRuntimeDrainDriver{}
	manager := RuntimeLifecycleManager{Store: store, Driver: driver, Grace: 2 * time.Minute, BatchSize: 10}

	err := manager.SweepOnce(context.Background())
	if !errors.Is(err, ErrRuntimeLeaseLost) {
		t.Fatalf("SweepOnce() error = %v, want ErrRuntimeLeaseLost", err)
	}
	if len(driver.resumed) != 0 {
		t.Fatalf("fenced worker must not resume: %v", driver.resumed)
	}
}

func TestRuntimeLifecycleSweepReportsDrainAndResumeFailures(t *testing.T) {
	lease := RuntimeLease{InstanceID: "dddddddd-dddd-4ddd-8ddd-dddddddddddd", OwnerID: "worker-d", Epoch: 5}
	store := &fakeRuntimeIdleStore{
		candidates: []RuntimeIdleCandidate{{Lease: lease}},
		sleepErr:   ErrRuntimeInstanceActive,
	}
	driver := &fakeRuntimeDrainDriver{resumeErr: errors.New("worker failed to resume")}
	manager := RuntimeLifecycleManager{Store: store, Driver: driver, Grace: 2 * time.Minute, BatchSize: 10}

	if err := manager.SweepOnce(context.Background()); err == nil {
		t.Fatal("SweepOnce() should report a resume failure")
	}

	store.sleepErr = nil
	driver.drainErr = errors.New("checkpoint failed")
	if err := manager.SweepOnce(context.Background()); err == nil {
		t.Fatal("SweepOnce() should report a drain failure")
	}
	if store.sleepCalls != 1 {
		t.Fatalf("sleep should not be attempted after drain failure; calls=%d", store.sleepCalls)
	}
}
