package linkview

import (
	"testing"

	"github.com/Xuzeipan/DaTap/internal/link"
	"github.com/egoist/mygo/ui"
)

func TestLinkViewRenderAndModeSwitch(t *testing.T) {
	k, _ := link.RandomKey()
	mgr, err := link.NewManagerWithKey(t.TempDir(), k, nil)
	if err != nil {
		t.Fatalf("NewManagerWithKey: %v", err)
	}
	defer mgr.Shutdown()

	st := NewState(mgr)
	defer st.Close()

	tt := ui.NewTester(st.View, 760, 620)
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if !tt.HasText("DaTap · 设备互联 (v2)") {
		t.Errorf("expected linkview title in rendered texts: %q", tt.Texts())
	}

	if err := tt.Click("仅局域网"); err != nil {
		t.Fatalf("click LAN route button: %v", err)
	}
	if mgr.View().Config.Route != link.RouteLan {
		t.Errorf("route = %q, want Lan", mgr.View().Config.Route)
	}

	if got := sideAt(10, 90, 360, 180); got != link.SideLeft {
		t.Errorf("sideAt left = %s, want Left", got)
	}
	if got := sideAt(180, 10, 360, 180); got != link.SideTop {
		t.Errorf("sideAt top = %s, want Top", got)
	}
}
