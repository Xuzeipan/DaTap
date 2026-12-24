package updateview

import (
	"context"
	"testing"

	"github.com/Xuzeipan/DaTap/internal/updates"
	"github.com/egoist/mygo/ui"
)

type stubBackend struct{}

func (stubBackend) Enabled() bool                                       { return true }
func (stubBackend) Check(context.Context) (updates.Candidate, error)    { return nil, nil }
func (stubBackend) Relaunch()                                           {}

func TestUpdateViewRender(t *testing.T) {
	mgr := updates.NewManager("1.0.0", stubBackend{}, nil)
	st := NewState(mgr)
	defer st.Close()

	tt := ui.NewTester(st.View, 460, 520)
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if !tt.HasText("关于 DaTap") || !tt.HasText("1.0.0") {
		t.Errorf("expected app title and version in rendered view, got %q", tt.Texts())
	}
}
