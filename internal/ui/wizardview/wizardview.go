package wizardview

import (
	"fmt"
	"image"
	"math"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/Xuzeipan/DaTap/internal/pets"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Options wires the wizard window to app-level callbacks.
type Options struct {
	PetsDir        string
	HasInputPerm   func() bool
	OpenInputPrefs func()
	OnSaved        func(petID string)
}

// State holds all reactive state for the native pet creation wizard.
type State struct {
	opts Options

	mu           sync.Mutex
	win          *mygo.Window
	sourceImg    image.Image
	sheet        *ProcessedSheet
	bitmaps      map[string]*ui.Bitmap
	calPts       [3][2]float64 // 0=esc, 1=backspace, 2=lctrl in 420×315 space
	draggingPt   int           // -1 if none, else 0..2
	dirty        atomic.Bool
	saving       atomic.Bool
	closePending atomic.Bool
	procSeq      atomic.Uint64

	// Reactive signals
	PetID       *ui.Signal[string]
	PetName     *ui.Signal[string]
	CharDesc    *ui.Signal[string]
	StyleIdx    *ui.Signal[int]
	BgMode      *ui.Signal[BgMode]
	Prompt      *ui.Signal[string]
	CopyLabel   *ui.Signal[string]
	Threshold   *ui.Signal[float64]
	Softness    *ui.Signal[float64]
	SpillPct    *ui.Signal[float64]
	KBEnabled   *ui.Signal[bool]
	HasSheet    *ui.Signal[bool]
	Processing  *ui.Signal[bool]
	StatusText  *ui.Signal[string]
	StatusKind  *ui.Signal[string] // "", "ok", "err"
	previewTick *ui.Signal[int]
	calTick     *ui.Signal[int]
}

// NewState initializes a new wizard controller.
func NewState(opts Options) *State {
	st := &State{
		opts:       opts,
		bitmaps:    make(map[string]*ui.Bitmap),
		calPts:     [3][2]float64{{345, 198}, {216, 224}, {318, 171}},
		draggingPt: -1,
		PetID:      ui.NewSignal(""),
		PetName:    ui.NewSignal(""),
		CharDesc:   ui.NewSignal(""),
		StyleIdx:   ui.NewSignal(0),
		BgMode:     ui.NewSignal(BgGreen),
		Prompt:     ui.NewSignal(""),
		CopyLabel:  ui.NewSignal("复制提示词"),
		Threshold:  ui.NewSignal(35.0),
		Softness:   ui.NewSignal(45.0),
		SpillPct:   ui.NewSignal(85.0),
		KBEnabled:  ui.NewSignal(true),
		HasSheet:   ui.NewSignal(false),
		Processing: ui.NewSignal(false),
		StatusText: ui.NewSignal("请先生成或拖入 3×2 精灵图。"),
		StatusKind: ui.NewSignal(""),
		previewTick: ui.NewSignal(0),
		calTick:     ui.NewSignal(0),
	}
	st.RefreshPrompt()
	return st
}

// AttachWindow binds the MyGo window and installs its close guard.
func (st *State) AttachWindow(w *mygo.Window) {
	st.mu.Lock()
	st.win = w
	st.mu.Unlock()
	if w == nil {
		return
	}
	w.OnClose(func(e *mygo.CloseEvent) {
		if st.saving.Load() || st.closePending.Load() {
			e.PreventDefault()
			return
		}
		if !st.dirty.Load() {
			return
		}
		e.PreventDefault()
		st.closePending.Store(true)
		go func() {
			defer st.closePending.Store(false)
			res, err := mygo.Dialog.Message(mygo.MessageOptions{
				Title:   "DaTap · 未保存作品",
				Message: "作品尚未保存，关闭后会丢失本次修改。确定放弃吗？",
				Buttons: []string{"放弃并关闭", "返回保存"},
			})
			if err == nil && res.Button == 0 {
				st.dirty.Store(false)
				w.Close()
			}
		}()
	})
}

// NotifyExitBlocked displays a warning when the user tries to quit while the wizard is open.
func (st *State) NotifyExitBlocked() {
	st.runOnUI(func() {
		st.StatusText.Set("请先保存作品并关闭向导，再从托盘退出。")
		st.StatusKind.Set("err")
	})
}

// IsDirty reports whether the wizard has unsaved edits.
func (st *State) IsDirty() bool {
	return st.dirty.Load()
}

// RefreshPrompt recomputes the AI prompt signal from current character/style/background settings.
func (st *State) RefreshPrompt() {
	idx := st.StyleIdx.Peek()
	if idx < 0 || idx >= len(StylePresets) {
		idx = 0
	}
	st.Prompt.Set(BuildPrompt(st.CharDesc.Peek(), StylePresets[idx].Prompt, st.BgMode.Peek()))
}

// LoadFile decodes an image file from disk and triggers async 3×2 chroma-key slicing.
func (st *State) LoadFile(path string) {
	f, err := os.Open(path)
	if err != nil {
		st.setStatus("打开图片失败："+err.Error(), "err")
		return
	}
	defer f.Close()

	img, _, err := image.Decode(f)
	if err != nil {
		st.setStatus("无法解析该图片文件："+err.Error(), "err")
		return
	}
	st.LoadImage(img)
}

// LoadImage sets the source 3×2 sprite sheet and starts chroma-key processing.
func (st *State) LoadImage(img image.Image) {
	st.dirty.Store(true)
	st.mu.Lock()
	st.sourceImg = img
	st.mu.Unlock()
	st.Reprocess()
}

// Reprocess runs ProcessSheet in a background goroutine and updates previews on completion.
func (st *State) Reprocess() {
	st.mu.Lock()
	src := st.sourceImg
	st.mu.Unlock()
	if src == nil {
		return
	}
	seq := st.procSeq.Add(1)
	params := ChromaParams{
		Mode:      st.BgMode.Peek(),
		Threshold: st.Threshold.Peek(),
		Softness:  st.Softness.Peek(),
		Spill:     st.SpillPct.Peek() / 100.0,
	}
	st.runOnUI(func() {
		st.Processing.Set(true)
		st.StatusText.Set("正在切图并抠图…")
		st.StatusKind.Set("")
	})

	go func() {
		res, err := ProcessSheet(src, params)
		if st.procSeq.Load() != seq {
			return
		}
		if err != nil {
			st.runOnUI(func() {
				st.Processing.Set(false)
				st.StatusText.Set(err.Error())
				st.StatusKind.Set("err")
			})
			return
		}
		bms := make(map[string]*ui.Bitmap, len(res.Images))
		for file, im := range res.Images {
			bms[file] = ui.NewBitmap(im)
		}
		st.mu.Lock()
		st.sheet = res
		st.bitmaps = bms
		st.mu.Unlock()

		st.runOnUI(func() {
			st.Processing.Set(false)
			st.HasSheet.Set(true)
			st.previewTick.Update(func(v int) int { return v + 1 })
			st.calTick.Update(func(v int) int { return v + 1 })
			st.StatusText.Set("已自动切图并抠图完成！可拖动 3 个橙点对齐键盘，确认后点击保存。")
			st.StatusKind.Set("ok")
		})
	}()
}

// SavePack validates and writes the pet pack to disk, then calls opts.OnSaved.
func (st *State) SavePack() {
	if st.saving.Load() {
		return
	}
	id := strings.TrimSpace(st.PetID.Peek())
	name := strings.TrimSpace(st.PetName.Peek())
	if name == "" {
		name = id
	}
	if !pets.ValidName(id) || strings.HasPrefix(id, "__") {
		st.setStatus("宠物 ID 非法：不能包含 / \\ : 且不能以 . 或 __ 开头", "err")
		return
	}
	st.mu.Lock()
	sheet := st.sheet
	pts := st.calPts
	st.mu.Unlock()
	if sheet == nil {
		st.setStatus("请先导入并处理 3×2 精灵图", "err")
		return
	}

	var kb *pets.KeyboardQuad
	if st.KBEnabled.Peek() {
		kb = &pets.KeyboardQuad{
			Esc:       pts[0],
			Backspace: pts[1],
			LCtrl:     pts[2],
		}
	}
	manifest := pets.Manifest{
		Name: name,
		Mode: "desk",
		Desk: &pets.DeskAssets{
			Body:       "desk_idle.png",
			TapLeft:    "desk_tap_left.png",
			TapRight:   "desk_tap_right.png",
			MouseLeft:  "desk_mouse_left.png",
			MouseRight: "desk_mouse_right.png",
			Sleep:      "desk_sleep.png",
		},
		Keyboard:       kb,
		KeyHoldMs:      110,
		IdleToSleepSec: 60,
	}

	st.saving.Store(true)
	st.setStatus("正在保存宠物包并切换…", "")
	go func() {
		defer st.saving.Store(false)
		if err := pets.Save(id, st.opts.PetsDir, manifest, sheet.PNGBytes); err != nil {
			st.setStatus("保存失败："+err.Error(), "err")
			return
		}
		st.dirty.Store(false)
		st.setStatus(fmt.Sprintf("已保存「%s」并切换为当前桌面宠物！", name), "ok")
		if st.opts.OnSaved != nil {
			st.opts.OnSaved(id)
		}
	}()
}

func (st *State) setStatus(text, kind string) {
	st.runOnUI(func() {
		st.StatusText.Set(text)
		st.StatusKind.Set(kind)
	})
}

func (st *State) runOnUI(fn func()) {
	st.mu.Lock()
	w := st.win
	st.mu.Unlock()
	if w != nil {
		w.Update(fn)
	} else {
		fn()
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

// View builds the native wizard interface.
func (st *State) View() {
	ui.ScrollView().
		Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(20)).
		Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
				st.renderHeader()
				st.renderStep1Prompt()
				st.renderStep2Import()
				st.renderStep3Calibration()
				st.renderStep4Save()
			})
		})
}

func (st *State) renderHeader() {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
		ui.Column().Style(s.Gap(2)).Children(func() {
			ui.Text("DaTap · 创建宠物向导").Style(s.FontSize(20), s.FontWeight(s.Bold))
			ui.Text("生成 3×2 精灵图提示词 → 导入自动抠图切分 → 标定键盘背光 → 保存即用").Style(mutedText)
		})
		if runtime.GOOS == "darwin" && st.opts.HasInputPerm != nil {
			if st.opts.HasInputPerm() {
				ui.Text("✓ 输入监控已授权").Style(s.FontSize(12), s.TextColor(s.RGBA(34, 197, 94, 255)))
			} else {
				ui.Button("⚠ 未授予输入监控权限 · 去设置").OnClick(func() {
					if st.opts.OpenInputPrefs != nil {
						st.opts.OpenInputPrefs()
					}
				})
			}
		}
	})
}

func (st *State) renderStep1Prompt() {
	ui.Column().Style(cardStyle).Children(func() {
		ui.Text("1. 基本信息与 AI 提示词").Style(sectionTitle)

		ui.Row().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
			ui.Column().Style(s.Grow(1), s.Gap(4)).Children(func() {
				ui.Text("宠物 ID（文件夹名）").Style(mutedText)
				ui.TextInput(st.PetID).Placeholder("例如：shiba-cat").OnChange(func() {
					st.dirty.Store(true)
				})
			})
			ui.Column().Style(s.Grow(1), s.Gap(4)).Children(func() {
				ui.Text("显示名称").Style(mutedText)
				ui.TextInput(st.PetName).Placeholder("例如：柴犬小宝").OnChange(func() {
					st.dirty.Store(true)
				})
			})
		})

		ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
			ui.Text("角色外貌描述（中英文皆可）").Style(mutedText)
			ui.TextInput(st.CharDesc).Placeholder("例如：cute plump orange tabby cat wearing headphones").OnChange(func() {
				st.dirty.Store(true)
				st.RefreshPrompt()
			})
		})

		ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
			for i, preset := range StylePresets {
				idx := i
				ui.Button(preset.Label).OnClick(func() {
					st.dirty.Store(true)
					st.StyleIdx.Set(idx)
					st.RefreshPrompt()
				})
			}
			ui.Button("绿幕 #00FF00").OnClick(func() {
				st.dirty.Store(true)
				st.BgMode.Set(BgGreen)
				st.RefreshPrompt()
				st.Reprocess()
			})
			ui.Button("品红 #FF00FF").OnClick(func() {
				st.dirty.Store(true)
				st.BgMode.Set(BgMagenta)
				st.RefreshPrompt()
				st.Reprocess()
			})
		})

		ui.TextArea(st.Prompt).ReadOnly(true).Style(s.Width(s.Fill), s.Height(110))

		ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
			ui.Button(st.CopyLabel).OnClick(func() {
				mygo.Clipboard.WriteText(st.Prompt.Peek())
				st.CopyLabel.Set("已复制 ✓")
			})
			ui.Text(func() string {
				if st.BgMode.Get() == BgMagenta {
					return "当前背景色键：品红 (#FF00FF)"
				}
				return "当前背景色键：绿幕 (#00FF00)"
			}).Style(mutedText)
		})
	})
}

func (st *State) renderStep2Import() {
	ui.Column().Style(cardStyle).Children(func() {
		ui.Text("2. 导入 3×2 精灵图并自动抠图").Style(sectionTitle)

		ui.Box().
			OnFileDrop(func(files []string) {
				if len(files) > 0 {
					st.LoadFile(files[0])
				}
			}).
			Style(
				s.Width(s.Fill),
				s.Padding(18),
				s.Radius(10),
				s.BorderWidth(1),
				s.BorderColor(s.Palette.Border),
				s.Align(s.Center),
				s.Justify(s.Center),
			).
			Children(func() {
				ui.Column().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Text("将 3×2 精灵图拖放到这里，或点击下方按钮选择文件").Style(mutedText)
					ui.Button("选择精灵图…").OnClick(func() {
						go func() {
							paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
								Title: "选择 3×2 精灵图",
								Filters: []mygo.FileFilter{
									{Name: "图片文件", Extensions: []string{"png", "jpg", "jpeg", "webp"}},
								},
							})
							if err == nil && len(paths) > 0 {
								st.LoadFile(paths[0])
							}
						}()
					})
				})
			})

		ui.Show(func() bool { return st.HasSheet.Get() }, func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
				st.renderChromaSliders()
				st.renderPreviewGrid()
			})
		})
	})
}

func (st *State) renderChromaSliders() {
	ui.Row().Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
		ui.Column().Style(s.Grow(1), s.Gap(4)).Children(func() {
			ui.Text(func() string { return fmt.Sprintf("抠图阈值：%.0f", st.Threshold.Get()) }).Style(mutedText)
			ui.Slider(st.Threshold, 5, 120).OnChange(func() {
				st.dirty.Store(true)
				st.Reprocess()
			})
		})
		ui.Column().Style(s.Grow(1), s.Gap(4)).Children(func() {
			ui.Text(func() string { return fmt.Sprintf("边缘柔化：%.0f", st.Softness.Get()) }).Style(mutedText)
			ui.Slider(st.Softness, 1, 120).OnChange(func() {
				st.dirty.Store(true)
				st.Reprocess()
			})
		})
		ui.Column().Style(s.Grow(1), s.Gap(4)).Children(func() {
			ui.Text(func() string { return fmt.Sprintf("去溢色：%.0f%%", st.SpillPct.Get()) }).Style(mutedText)
			ui.Slider(st.SpillPct, 0, 100).OnChange(func() {
				st.dirty.Store(true)
				st.Reprocess()
			})
		})
	})
}

func (st *State) renderPreviewGrid() {
	for row := 0; row < 2; row++ {
		r := row
		ui.Row().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			for col := 0; col < 3; col++ {
				spec := PoseSpecs[r*3+col]
				file := spec.File
				label := spec.Label
				ui.Column().Style(s.Grow(1), s.Gap(4), s.Align(s.Center)).Children(func() {
					preview := ui.Box().
						Style(s.Width(s.Fill), s.Height(110), s.Radius(8), s.BorderWidth(1), s.BorderColor(s.Palette.Border)).
						Draw(func(p *ui.Painter, rect ui.Rect) {
							drawCheckerboard(p, rect)
							st.mu.Lock()
							bm := st.bitmaps[file]
							st.mu.Unlock()
							if bm != nil {
								p.Image(bm, rect, ui.Contain)
							}
						})
					ui.Effect(func() {
						_ = st.previewTick.Get()
						preview.Repaint()
					})
					ui.Text(label).Style(mutedText)
				})
			}
		})
	}
}

func (st *State) renderStep3Calibration() {
	ui.Show(func() bool { return st.HasSheet.Get() }, func() {
		ui.Column().Style(cardStyle).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				ui.Text("3. 键盘背光三点标定（ESC / Backspace / Left Ctrl）").Style(sectionTitle)
				ui.Checkbox(st.KBEnabled, "启用背光高亮")
			})

			ui.Show(func() bool { return st.KBEnabled.Get() }, func() {
				const stageW = 420.0
				const stageH = 315.0
				calStage := ui.Box().
					Style(s.Width(stageW), s.Height(stageH), s.Radius(8), s.BorderWidth(1), s.BorderColor(s.Palette.Border)).
					OnPointer(func(ev ui.PointerEvent) {
						st.handleCalibrationPointer(ev, stageW, stageH)
					}).
					Draw(func(p *ui.Painter, r ui.Rect) {
						drawCheckerboard(p, r)

						st.mu.Lock()
						bm := st.bitmaps["desk_idle.png"]
						pts := st.calPts
						st.mu.Unlock()

						if bm != nil {
							p.Image(bm, r, ui.Contain)
						}
						drawCalibrationOverlay(p, r, pts)
					})
				ui.Effect(func() {
					_ = st.calTick.Get()
					calStage.Repaint()
				})
			})
		})
	})
}

func (st *State) handleCalibrationPointer(ev ui.PointerEvent, stageW, stageH float32) {
	px := float64(ev.X) / float64(stageW) * 420.0
	py := float64(ev.Y) / float64(stageH) * 315.0
	px = math.Max(0, math.Min(420, px))
	py = math.Max(0, math.Min(315, py))

	st.mu.Lock()
	switch ev.Kind {
	case ui.PointerPress:
		bestIdx := -1
		bestDist := 22.0
		for i, pt := range st.calPts {
			d := math.Hypot(pt[0]-px, pt[1]-py)
			if d < bestDist {
				bestDist = d
				bestIdx = i
			}
		}
		st.draggingPt = bestIdx
		if bestIdx >= 0 {
			st.dirty.Store(true)
		}
	case ui.PointerMove:
		if st.draggingPt >= 0 {
			st.calPts[st.draggingPt] = [2]float64{math.Round(px), math.Round(py)}
			st.mu.Unlock()
			st.calTick.Update(func(v int) int { return v + 1 })
			return
		}
	case ui.PointerRelease, ui.PointerCancel:
		st.draggingPt = -1
	}
	st.mu.Unlock()
}

func (st *State) renderStep4Save() {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
		ui.Text(st.StatusText).Style(s.FontSize(13))
		ui.PrimaryButton("保存并切换为当前宠物").OnClick(func() {
			st.SavePack()
		})
	})
}

func drawCheckerboard(p *ui.Painter, r ui.Rect) {
	const cell = float32(10)
	light := s.RGBA(238, 238, 242, 255)
	dark := s.RGBA(218, 218, 224, 255)
	p.Fill(r, light, 0)
	for y := r.Y; y < r.Y+r.H; y += cell {
		rowIdx := int((y - r.Y) / cell)
		for x := r.X; x < r.X+r.W; x += cell {
			colIdx := int((x - r.X) / cell)
			if (rowIdx+colIdx)%2 == 1 {
				w := cell
				if x+w > r.X+r.W {
					w = r.X + r.W - x
				}
				h := cell
				if y+h > r.Y+r.H {
					h = r.Y + r.H - y
				}
				p.Fill(ui.Rect{X: x, Y: y, W: w, H: h}, dark, 0)
			}
		}
	}
}

func drawCalibrationOverlay(p *ui.Painter, r ui.Rect, pts [3][2]float64) {
	toScreen := func(pt [2]float64) (float32, float32) {
		return r.X + float32(pt[0]/420.0)*r.W, r.Y + float32(pt[1]/315.0)*r.H
	}
	ex, ey := toScreen(pts[0])
	bx, by := toScreen(pts[1])
	cx, cy := toScreen(pts[2])
	rx := bx + (cx - ex)
	ry := by + (cy - ey)

	var poly ui.Path
	poly.MoveTo(ex, ey)
	poly.LineTo(bx, by)
	poly.LineTo(rx, ry)
	poly.LineTo(cx, cy)
	poly.Close()
	p.FillPath(&poly, s.RGBA(255, 126, 88, 56))
	p.StrokePath(&poly, 1.5, s.RGBA(255, 126, 88, 230))

	// 5 row guide lines
	for i := 1; i < 5; i++ {
		t := float32(i) / 5.0
		var line ui.Path
		line.MoveTo(ex+(cx-ex)*t, ey+(cy-ey)*t)
		line.LineTo(bx+(rx-bx)*t, by+(ry-by)*t)
		p.StrokePath(&line, 1.0, s.RGBA(255, 200, 170, 180))
	}

	// 3 draggable corner handles
	handleColors := [3]s.Color{
		s.RGBA(255, 92, 51, 255),  // ESC
		s.RGBA(255, 152, 51, 255), // Backspace
		s.RGBA(255, 196, 51, 255), // LCtrl
	}
	for i, pt := range pts {
		hx, hy := toScreen(pt)
		var dot ui.Path
		dot.Circle(hx, hy, 6)
		p.FillPath(&dot, handleColors[i])
		p.StrokePath(&dot, 1.5, s.RGBA(255, 255, 255, 255))
	}
}
