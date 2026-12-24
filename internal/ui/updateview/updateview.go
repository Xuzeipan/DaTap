package updateview

import (
	"context"
	"fmt"
	"sync"

	"github.com/Xuzeipan/DaTap/internal/updates"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var phaseLabels = map[updates.Phase]string{
	updates.PhaseIdle:        "准备检查更新",
	updates.PhaseChecking:    "正在检查更新…",
	updates.PhaseAvailable:   "有新版本可用",
	updates.PhaseCurrent:     "已是最新版本",
	updates.PhaseDownloading: "正在下载并验证签名…",
	updates.PhaseReady:       "已验证签名，可以安装",
	updates.PhaseInstalling:  "正在安装，即将重启…",
	updates.PhaseError:       "暂时无法检查更新",
}

// State binds an updates.Manager to a native MyGo window.
type State struct {
	mgr    *updates.Manager
	mu     sync.Mutex
	win    *mygo.Window
	unsub  func()
	status *ui.Signal[updates.Status]
}

// NewState creates an updateview controller subscribed to mgr.
func NewState(mgr *updates.Manager) *State {
	st := &State{
		mgr:    mgr,
		status: ui.NewSignal(mgr.Status()),
	}
	st.unsub = mgr.Subscribe(func(next updates.Status) {
		st.mu.Lock()
		w := st.win
		st.mu.Unlock()
		if w != nil {
			w.Update(func() { st.status.Set(next) })
		} else {
			st.status.Set(next)
		}
	})
	return st
}

// AttachWindow binds the MyGo window for UI-thread marshaling.
func (st *State) AttachWindow(w *mygo.Window) {
	st.mu.Lock()
	st.win = w
	st.mu.Unlock()
}

// Close unsubscribes from updates.Manager.
func (st *State) Close() {
	if st.unsub != nil {
		st.unsub()
		st.unsub = nil
	}
}

func formatMB(bytes int64) string {
	return fmt.Sprintf("%.1f MB", float64(bytes)/1048576.0)
}

var (
	cardStyle = s.Of(
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.Radius(12),
		s.Padding(16),
		s.Gap(10),
		s.Width(s.Fill),
	)
	mutedText = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
)

// View renders the native About & Software Update window.
func (st *State) View() {
	ui.ScrollView().
		Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(20)).
		Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(14)).Children(func() {
				ui.Column().Style(s.Gap(2)).Children(func() {
					ui.Text("关于 DaTap").Style(s.FontSize(20), s.FontWeight(s.Bold))
					ui.Text("纯 Go + MyGo 原生桌面宠物").Style(mutedText)
				})

				ui.Show(func() bool { return st.status.Get().RolledBack != "" }, func() {
					ui.Box().
						Style(
							s.Width(s.Fill),
							s.Background(s.RGBA(245, 158, 11, 36)),
							s.BorderWidth(1),
							s.BorderColor(s.RGBA(245, 158, 11, 160)),
							s.Radius(8),
							s.Padding(10),
						).
						Children(func() {
							ui.Text(func() string {
								return fmt.Sprintf("上一版本 (%s) 启动未完成，已自动回滚到当前稳定版本。", st.status.Get().RolledBack)
							}).Style(s.FontSize(12))
						})
				})

				ui.Column().Style(cardStyle).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween)).Children(func() {
						ui.Text("当前版本").Style(mutedText)
						ui.Text(func() string { return st.status.Get().Current }).Style(s.FontWeight(s.Bold))
					})
					ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween)).Children(func() {
						ui.Text("最新版本").Style(mutedText)
						ui.Text(func() string {
							cur := st.status.Get()
							if cur.Latest != "" {
								return cur.Latest
							}
							if cur.Phase == updates.PhaseCurrent {
								return cur.Current
							}
							return "尚未获取"
						}).Style(s.FontWeight(s.Bold))
					})
					ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween)).Children(func() {
						ui.Text("状态").Style(mutedText)
						ui.Text(func() string {
							p := st.status.Get().Phase
							if lbl, ok := phaseLabels[p]; ok {
								return lbl
							}
							return string(p)
						})
					})

					ui.Show(func() bool { return st.status.Get().Phase == updates.PhaseDownloading }, func() {
						ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
							bar := ui.Box().
								Style(s.Width(s.Fill), s.Height(8), s.Radius(4)).
								Draw(func(p *ui.Painter, r ui.Rect) {
									cur := st.status.Peek()
									p.Fill(r, s.RGBA(128, 128, 140, 60), 4)
									if cur.Total > 0 {
										frac := float32(cur.Downloaded) / float32(cur.Total)
										if frac > 1 {
											frac = 1
										}
										p.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W * frac, H: r.H}, s.RGBA(255, 126, 88, 255), 4)
									}
								})
							ui.Effect(func() {
								cur := st.status.Get()
								_ = cur.Downloaded
								_ = cur.Total
								bar.Repaint()
							})
							ui.Text(func() string {
								cur := st.status.Get()
								if cur.Total > 0 {
									return fmt.Sprintf("%s / %s", formatMB(cur.Downloaded), formatMB(cur.Total))
								}
								return fmt.Sprintf("已下载 %s", formatMB(cur.Downloaded))
							}).Style(mutedText)
						})
					})
				})

				ui.Column().Style(cardStyle).Children(func() {
					ui.Text("更新说明").Style(s.FontSize(14), s.FontWeight(s.Bold))
					ui.Text(func() string {
						if n := st.status.Get().Notes; n != "" {
							return n
						}
						return "暂无新版本说明。"
					}).Style(s.FontSize(13))
				})

				ui.Show(func() bool { return st.status.Get().Error != "" }, func() {
					ui.Box().
						Style(
							s.Width(s.Fill),
							s.Background(s.RGBA(239, 68, 68, 30)),
							s.BorderWidth(1),
							s.BorderColor(s.RGBA(239, 68, 68, 160)),
							s.Radius(8),
							s.Padding(10),
						).
						Children(func() {
							ui.Text(func() string { return st.status.Get().Error }).Style(s.FontSize(12), s.TextColor(s.RGBA(220, 38, 38, 255)))
						})
				})

				ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Justify(s.End)).Children(func() {
					ui.Button("检查更新").OnClick(func() {
						go st.mgr.Check(context.Background())
					})
					ui.Show(func() bool {
						p := st.status.Get().Phase
						return p == updates.PhaseAvailable || p == updates.PhaseDownloading || p == updates.PhaseInstalling
					}, func() {
						ui.PrimaryButton(func() string {
							switch st.status.Get().Phase {
							case updates.PhaseDownloading:
								return "下载中…"
							case updates.PhaseInstalling:
								return "安装中…"
							default:
								return "下载并安装更新"
							}
						}).OnClick(func() {
							go func() { _ = st.mgr.Install(context.Background()) }()
						})
					})
				})
			})
		})
}
