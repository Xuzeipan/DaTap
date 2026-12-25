package linkview

import (
	"fmt"
	"math"
	"runtime"
	"strings"
	"sync"

	"github.com/Xuzeipan/DaTap/internal/link"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// State binds a link.Manager to a native MyGo window with push-based updates.
type State struct {
	mgr      *link.Manager
	mu       sync.Mutex
	win      *mygo.Window
	unsub    func()
	view     *ui.Signal[*link.View]
	manualIP *ui.Signal[string]
}

// NewState creates a linkview controller subscribed to mgr.
func NewState(mgr *link.Manager) *State {
	initSnap := mgr.View()
	st := &State{
		mgr:      mgr,
		view:     ui.NewSignal(&initSnap),
		manualIP: ui.NewSignal(""),
	}
	st.unsub = mgr.Subscribe(func(next link.View) {
		snap := next
		st.mu.Lock()
		w := st.win
		st.mu.Unlock()
		if w != nil {
			w.Update(func() { st.view.Set(&snap) })
		} else {
			st.view.Set(&snap)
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

// Close unsubscribes from link.Manager.
func (st *State) Close() {
	if st.unsub != nil {
		st.unsub()
		st.unsub = nil
	}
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
	sectionTitle = s.Of(s.FontSize(15), s.FontWeight(s.Bold))
	mutedText    = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
)

// View renders the native Device Link preferences and pairing window.
func (st *State) View() {
	ui.ScrollView().
		Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(20)).
		Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(14)).Children(func() {
				st.renderHeader()
				st.renderPairingCard()
				st.renderDevicesCard()
				st.renderLayoutCard()
				st.renderOptionsCard()
			})
		})
}

func (st *State) renderHeader() {
	ui.Column().Style(cardStyle).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
			ui.Column().Style(s.Gap(2)).Children(func() {
				ui.Text("DaTap · 设备互联 (v2)").Style(s.FontSize(20), s.FontWeight(s.Bold))
				ui.Text(func() string {
					v := st.view.Get()
					ips := "无局域网地址"
					if len(v.LocalIPs) > 0 {
						ips = strings.Join(v.LocalIPs, ", ")
					}
					return fmt.Sprintf("本机 IP：%s · 状态：%s", ips, v.Status)
				}).Style(mutedText)
			})
			ui.PrimaryButton(func() string {
				if st.view.Get().Config.Enabled {
					return "关闭键鼠共享"
				}
				return "开启键鼠共享"
			}).OnClick(func() {
				cur := st.view.Peek().Config.Enabled
				st.mgr.SetEnabled(!cur)
			})
		})

		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text("传输方式：").Style(mutedText)
			ui.Button("自动（局域网/蓝牙）").OnClick(func() { st.mgr.SetRoute(link.RouteAuto) })
			ui.Button("仅局域网").OnClick(func() { st.mgr.SetRoute(link.RouteLan) })
			ui.Button("仅蓝牙").OnClick(func() { st.mgr.SetRoute(link.RouteBluetooth) })
			if runtime.GOOS == "darwin" {
				ui.Button("刷新蓝牙广播").OnClick(func() { st.mgr.ConnectBLE() })
			} else {
				ui.Button(func() string {
					if st.view.Get().BLEScanning {
						return "取消蓝牙扫描"
					}
					return "扫描蓝牙设备"
				}).OnClick(func() { st.mgr.ConnectBLE() })
			}
			ui.Text(func() string {
				v := st.view.Get()
				suffix := ""
				if v.Radio != "" {
					suffix = " · " + v.Radio
				}
				if v.Phase == "connected" {
					return fmt.Sprintf("当前：%s%s · RTT %d ms", v.Config.Route, suffix, v.RTTMs)
				}
				return fmt.Sprintf("当前：%s%s", v.Config.Route, suffix)
			}).Style(mutedText)
		})

		ui.Show(func() bool { return st.view.Get().Error != "" }, func() {
			ui.Text(func() string { return st.view.Get().Error }).Style(s.FontSize(12), s.TextColor(s.RGBA(220, 38, 38, 255)))
		})
	})
}

func (st *State) renderPairingCard() {
	ui.Show(func() bool { return st.view.Get().Phase == "pairing" }, func() {
		ui.Column().Style(cardStyle).Children(func() {
			ui.Text("核对 6 位安全配对码").Style(sectionTitle)
			ui.Text(func() string {
				v := st.view.Get()
				name := "对端设备"
				if v.Peer != nil {
					name = v.Peer.Name
				}
				return fmt.Sprintf("请确认与「%s」屏幕上显示相同的 6 位数字：", name)
			}).Style(mutedText)
			ui.Text(func() string { return st.view.Get().Code }).Style(s.FontSize(32), s.FontWeight(s.Bold))
			ui.Row().Style(s.Gap(10)).Children(func() {
				ui.PrimaryButton("核对一致并信任").OnClick(func() {
					st.mgr.ConfirmPairing(true)
				})
				ui.Button("仅本次连接").OnClick(func() {
					st.mgr.ConfirmPairing(false)
				})
				ui.Button("取消并断开").OnClick(func() {
					st.mgr.Disconnect()
				})
			})
		})
	})
}

func (st *State) renderDevicesCard() {
	ui.Column().Style(cardStyle).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
			ui.Text("附近设备与手动连接").Style(sectionTitle)
			ui.Show(func() bool { return st.view.Get().Phase == "connected" }, func() {
				ui.Row().Style(s.Gap(8)).Children(func() {
					ui.PrimaryButton("切换控制设备").OnClick(func() { st.mgr.ToggleControl() })
					ui.Button("断开连接").OnClick(func() { st.mgr.Disconnect() })
				})
			})
		})

		ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			ui.TextInput(st.manualIP).Placeholder("输入局域网 IP（例如 192.168.1.42）").Style(s.Grow(1))
			ui.Button("直连").OnClick(func() {
				ip := strings.TrimSpace(st.manualIP.Peek())
				if ip == "" {
					return
				}
				if !strings.Contains(ip, ":") {
					ip = fmt.Sprintf("%s:%d", ip, link.Port)
				}
				st.mgr.ConnectAddr(ip)
			})
		})

		ui.Show(func() bool { return len(st.view.Get().Nearby) == 0 }, func() {
			ui.Text("暂未发现同网段 v2 设备（支持 mDNS 与 UDP 47321 广播发现）。").Style(mutedText)
		})

		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			ui.For(
				func() []link.Peer { return st.view.Get().Nearby },
				func(p link.Peer) string { return p.ID },
				func(p link.Peer) {
					peer := p
					tag := "v2"
					if !peer.Compatible {
						tag = "版本不兼容"
					}
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
						ui.Text(fmt.Sprintf("%s (%s · %s · %s)", peer.Name, peer.OS, peer.IP, tag)).Style(mutedText)
						if peer.Compatible && peer.IP.IsValid() {
							ui.Button("连接").OnClick(func() {
								st.mgr.ConnectAddr(fmt.Sprintf("%s:%d", peer.IP, link.Port))
							})
						}
					})
				},
			)
		})

		ui.Text(func() string {
			v := st.view.Get()
			if len(v.Config.Trusted) == 0 {
				return "已信任设备：无"
			}
			var names []string
			for _, t := range v.Config.Trusted {
				if t.IP == "" || t.IP == "invalid IP" {
					names = append(names, fmt.Sprintf("%s (蓝牙/已配对)", t.Name))
				} else {
					names = append(names, fmt.Sprintf("%s (%s)", t.Name, t.IP))
				}
			}
			return "已信任设备：" + strings.Join(names, "、")
		}).Style(mutedText)
	})
}

func (st *State) renderLayoutCard() {
	ui.Column().Style(cardStyle).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
			ui.Text("屏幕相对位置（点击或拖动四周吸附）").Style(sectionTitle)
			ui.Text(func() string {
				return fmt.Sprintf("对端位于本机：%s", sideLabel(st.view.Get().Side))
			}).Style(mutedText)
		})

		const stageW = float32(360)
		const stageH = float32(180)
		stage := ui.Box().
			Style(s.Width(stageW), s.Height(stageH), s.Radius(10), s.BorderWidth(1), s.BorderColor(s.Palette.Border)).
			OnPointer(func(ev ui.PointerEvent) {
				if ev.Kind == ui.PointerPress || (ev.Kind == ui.PointerMove && ev.Button == 0) {
					side := sideAt(ev.X, ev.Y, stageW, stageH)
					if side != st.view.Peek().Side {
						st.mgr.SetLayout(side)
					}
				}
			}).
			Draw(func(p *ui.Painter, r ui.Rect) {
				side := st.view.Peek().Side
				drawLayoutStage(p, r, side)
			})
		ui.Effect(func() {
			_ = st.view.Get().Side
			stage.Repaint()
		})
	})
}

func (st *State) renderOptionsCard() {
	ui.Column().Style(cardStyle).Children(func() {
		ui.Text("控制方向与快捷键").Style(sectionTitle)
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text("方向：").Style(mutedText)
			ui.Button("双向控制").OnClick(func() { st.updateMode(link.ModeBoth) })
			ui.Button("仅发送").OnClick(func() { st.updateMode(link.ModeSend) })
			ui.Button("仅接收").OnClick(func() { st.updateMode(link.ModeReceive) })
			ui.Text(func() string { return fmt.Sprintf("当前：%s", st.view.Get().LocalMode) }).Style(mutedText)
		})
		ui.Text("默认切换快捷键：Ctrl + Alt + Space · 紧急切回本机：Ctrl + Alt + Esc").Style(mutedText)
	})
}

func (st *State) updateMode(mode link.Mode) {
	opts := st.view.Peek().Config.Options
	opts.Mode = mode
	st.mgr.SetOptions(opts)
}

func sideAt(x, y, w, h float32) link.Side {
	dx := float64(x - w/2)
	dy := float64(y - h/2)
	if math.Abs(dx) >= math.Abs(dy) {
		if dx < 0 {
			return link.SideLeft
		}
		return link.SideRight
	}
	if dy < 0 {
		return link.SideTop
	}
	return link.SideBottom
}

func sideLabel(side link.Side) string {
	switch side {
	case link.SideLeft:
		return "左侧"
	case link.SideRight:
		return "右侧"
	case link.SideTop:
		return "上方"
	case link.SideBottom:
		return "下方"
	default:
		return string(side)
	}
}

func drawLayoutStage(p *ui.Painter, r ui.Rect, side link.Side) {
	p.Fill(r, s.RGBA(24, 24, 30, 18), 10)

	const bw = float32(96)
	const bh = float32(58)
	const gap = float32(10)

	cx := r.X + (r.W-bw)/2
	cy := r.Y + (r.H-bh)/2
	localRect := ui.Rect{X: cx, Y: cy, W: bw, H: bh}
	p.Fill(localRect, s.RGBA(59, 130, 246, 200), 8)

	peerRect := localRect
	switch side {
	case link.SideLeft:
		peerRect.X = cx - bw - gap
	case link.SideRight:
		peerRect.X = cx + bw + gap
	case link.SideTop:
		peerRect.Y = cy - bh - gap
	case link.SideBottom:
		peerRect.Y = cy + bh + gap
	}
	p.Fill(peerRect, s.RGBA(255, 126, 88, 210), 8)
}
