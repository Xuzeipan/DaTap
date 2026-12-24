package updates

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
)

type fakeCandidate struct {
	ver   string
	notes string
	err   error
}

func (f fakeCandidate) Version() string { return f.ver }
func (f fakeCandidate) Notes() string   { return f.notes }
func (f fakeCandidate) Install(ctx context.Context, progress func(int64, int64)) error {
	if progress != nil {
		progress(50, 100)
		progress(100, 100)
	}
	return f.err
}

type fakeBackend struct {
	enabled    bool
	cand       Candidate
	err        error
	relaunched atomic.Bool
}

func (b *fakeBackend) Enabled() bool { return b.enabled }
func (b *fakeBackend) Check(ctx context.Context) (Candidate, error) {
	return b.cand, b.err
}
func (b *fakeBackend) Relaunch() { b.relaunched.Store(true) }

func TestConcurrentChecksStartOnlyOneTask(t *testing.T) {
	m := NewManager("1.0.0", &fakeBackend{enabled: true}, nil)
	var wg sync.WaitGroup
	var started atomic.Int32
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if m.beginCheck() {
				started.Add(1)
			}
		}()
	}
	wg.Wait()
	if got := started.Load(); got != 1 {
		t.Fatalf("started = %d, want 1", got)
	}
}

func TestCheckingCannotInterruptDownloadOrInstall(t *testing.T) {
	m := NewManager("1.0.0", &fakeBackend{enabled: true}, nil)
	for _, p := range []Phase{PhaseDownloading, PhaseInstalling, PhaseReady} {
		m.mu.Lock()
		m.status.Phase = p
		m.mu.Unlock()
		if m.beginCheck() {
			t.Fatalf("beginCheck succeeded during phase %q", p)
		}
	}

	m.mu.Lock()
	m.status.Phase = PhaseError
	m.status.Error = "offline"
	m.mu.Unlock()
	if !m.beginCheck() {
		t.Fatal("beginCheck should succeed after PhaseError")
	}
	if st := m.Status(); st.Error != "" || st.Phase != PhaseChecking {
		t.Fatalf("unexpected status after beginCheck: %+v", st)
	}
}

func TestInstallBlockedWhileWizardOpen(t *testing.T) {
	wizardOpen := true
	fb := &fakeBackend{
		enabled: true,
		cand:    fakeCandidate{ver: "1.0.1", notes: "bugfixes"},
	}
	m := NewManager("1.0.0", fb, func() bool { return wizardOpen })
	m.Check(context.Background())

	if st := m.Status(); st.Phase != PhaseAvailable || st.Latest != "1.0.1" {
		t.Fatalf("unexpected status after Check: %+v", st)
	}

	if err := m.Install(context.Background()); err != nil {
		t.Fatalf("Install with wizard open returned err: %v", err)
	}
	if fb.relaunched.Load() {
		t.Fatal("should not relaunch while wizard is open")
	}
	if st := m.Status(); st.Error == "" {
		t.Fatal("expected user-facing wizard warning in status.Error")
	}

	// Closing wizard allows install & relaunch.
	wizardOpen = false
	if err := m.Install(context.Background()); err != nil {
		t.Fatalf("Install after closing wizard: %v", err)
	}
	if !fb.relaunched.Load() {
		t.Fatal("expected Relaunch() after successful Install")
	}
}
