package wizardview

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestWizardViewRenderAndPromptUpdate(t *testing.T) {
	st := NewState(Options{
		PetsDir:      t.TempDir(),
		HasInputPerm: func() bool { return true },
	})

	tt := ui.NewTester(st.View, 720, 660)
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if !tt.HasText("DaTap · 创建宠物向导") {
		t.Errorf("expected wizard title in rendered view")
	}

	if err := tt.Click("品红 #FF00FF"); err != nil {
		t.Fatalf("click magenta button: %v", err)
	}
	if st.BgMode.Peek() != BgMagenta {
		t.Fatalf("BgMode = %q, want magenta", st.BgMode.Peek())
	}
	if !st.IsDirty() {
		t.Fatal("expected wizard to become dirty after changing background mode")
	}
}
