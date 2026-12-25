package main

import (
	"context"
	"log"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Xuzeipan/DaTap/assets"
	"github.com/Xuzeipan/DaTap/internal/app"
	"github.com/Xuzeipan/DaTap/internal/ble"
	"github.com/Xuzeipan/DaTap/internal/input"
	"github.com/Xuzeipan/DaTap/internal/link"
	"github.com/Xuzeipan/DaTap/internal/pets"
	"github.com/Xuzeipan/DaTap/internal/platform"
	"github.com/Xuzeipan/DaTap/internal/ui/linkview"
	"github.com/Xuzeipan/DaTap/internal/ui/petview"
	"github.com/Xuzeipan/DaTap/internal/ui/updateview"
	"github.com/Xuzeipan/DaTap/internal/ui/wizardview"
	"github.com/Xuzeipan/DaTap/internal/updates"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func main() {
	dataDir, err := app.LegacyDataDir()
	if err != nil {
		log.Fatalf("resolve data dir: %v", err)
	}
	mygo.App.SetPath(mygo.PathUserData, dataDir)
	if !mygo.App.RequestSingleInstanceLock() {
		log.Println("[app] another DaTap instance is already running; exiting")
		os.Exit(0)
	}
	petsDir := app.PetsDir(dataDir)

	var settingsMu sync.Mutex
	settings := app.LoadSettings(dataDir)
	migRes := app.MigrateFromLegacy(dataDir, &settings, func() error {
		return mygo.App.SetOpenAtLogin(true)
	})
	if migRes.Migrated {
		log.Printf("[migrate] migrated from 0.3.x (size=%d%%, posImported=%v, autostartCleaned=%v)",
			migRes.ImportedSizePct, migRes.ImportedWindowPos, migRes.CleanedOldAutostart)
	}

	loadPetWithFallback := func(id string) *pets.LoadedPet {
		p, err := pets.Load(id, petsDir, assets.FS)
		if err == nil {
			return p
		}
		log.Printf("[pets] load %q failed: %v; falling back to default", id, err)
		p, err = pets.Load(pets.BuiltinDefault, petsDir, assets.FS)
		if err != nil {
			log.Fatalf("load builtin default pet: %v", err)
		}
		return p
	}

	initialPet := loadPetWithFallback(settings.PetID)
	winW, winH := petview.DimensionsForPct(settings.SizePct)
	petState := petview.NewState(initialPet, winW, winH)
	petState.SetFollowing(settings.Following)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var (
		petWin      *mygo.Window
		trayCtrl    *app.TrayController
		hook        *platform.Hook
		blePeriph   *ble.Peripheral
		visible     atomic.Bool
		bleActive   atomic.Bool
		moveTimer   *time.Timer
		curW, curH  = winW, winH
		wizardMu    sync.Mutex
		wizardWin   *mygo.Window
		wizardState *wizardview.State
		updateMu    sync.Mutex
		updateWin   *mygo.Window
		linkMu      sync.Mutex
		linkWin     *mygo.Window
	)
	visible.Store(true)

	linkMgr, err := link.NewManager(dataDir, nil)
	if err != nil {
		log.Printf("[link] init failed: %v", err)
	}

	isWizardOpen := func() bool {
		wizardMu.Lock()
		defer wizardMu.Unlock()
		return wizardWin != nil
	}

	appVersion := mygo.App.Version()
	if appVersion == "" {
		appVersion = "1.0.0"
	}
	updateMgr := updates.NewManager(appVersion, updates.MyGoBackend{}, isWizardOpen)

	saveSettings := func() {
		settingsMu.Lock()
		snap := settings
		settingsMu.Unlock()
		if err := app.SaveSettings(dataDir, snap); err != nil {
			log.Printf("[settings] save error: %v", err)
		}
	}

	selectPet := func(id string) {
		loaded := loadPetWithFallback(id)
		petState.ApplyPet(loaded)
		settingsMu.Lock()
		settings.PetID = loaded.ID
		settingsMu.Unlock()
		saveSettings()
		if trayCtrl != nil {
			trayCtrl.Refresh()
		}
	}

	openWizard := func() {
		updateMgr.WithWizard(func() {
			wizardMu.Lock()
			if wizardWin != nil {
				w := wizardWin
				wizardMu.Unlock()
				w.Show()
				w.Focus()
				return
			}
			ws := wizardview.NewState(wizardview.Options{
				PetsDir:        petsDir,
				HasInputPerm:   platform.HasInputPermission,
				OpenInputPrefs: func() { _ = platform.OpenInputSettings() },
				OnSaved: func(petID string) {
					if petWin != nil {
						petWin.Update(func() { selectPet(petID) })
					} else {
						selectPet(petID)
					}
				},
			})
			w := mygo.NewWindow(mygo.WindowOptions{
				Title:     "DaTap · 创建宠物向导",
				Width:     720,
				Height:    660,
				MinWidth:  640,
				MinHeight: 560,
				Content:   ui.View(ws.View),
			})
			ws.AttachWindow(w)
			w.OnClosed(func() {
				wizardMu.Lock()
				if wizardWin == w {
					wizardWin = nil
					wizardState = nil
				}
				wizardMu.Unlock()
			})
			wizardWin = w
			wizardState = ws
			wizardMu.Unlock()
		})
	}

	openUpdates := func() {
		updateMu.Lock()
		if updateWin != nil {
			w := updateWin
			updateMu.Unlock()
			w.Show()
			w.Focus()
			go updateMgr.Check(ctx)
			return
		}
		uv := updateview.NewState(updateMgr)
		w := mygo.NewWindow(mygo.WindowOptions{
			Title:     "关于 DaTap · 软件更新",
			Width:     460,
			Height:    520,
			MinWidth:  380,
			MinHeight: 440,
			Content:   ui.View(uv.View),
		})
		uv.AttachWindow(w)
		w.OnClosed(func() {
			uv.Close()
			updateMu.Lock()
			if updateWin == w {
				updateWin = nil
			}
			updateMu.Unlock()
		})
		updateWin = w
		updateMu.Unlock()

		go updateMgr.Check(ctx)
	}

	openLink := func() {
		if linkMgr == nil {
			return
		}
		linkMu.Lock()
		if linkWin != nil {
			w := linkWin
			linkMu.Unlock()
			w.Show()
			w.Focus()
			return
		}
		lv := linkview.NewState(linkMgr)
		w := mygo.NewWindow(mygo.WindowOptions{
			Title:     "DaTap · 设备互联",
			Width:     760,
			Height:    620,
			MinWidth:  660,
			MinHeight: 540,
			Content:   ui.View(lv.View),
		})
		lv.AttachWindow(w)
		w.OnClosed(func() {
			lv.Close()
			linkMu.Lock()
			if linkWin == w {
				linkWin = nil
			}
			linkMu.Unlock()
		})
		linkWin = w
		linkMu.Unlock()
	}

	blePeriph = ble.NewPeripheral(func(st ble.PeripheralState, errMsg string) {
		bleActive.Store(st == ble.StateAdvertising || st == ble.StateStarting || st == ble.StateAddingService)
		if errMsg != "" {
			log.Printf("[ble] state=%s err=%s", st, errMsg)
		} else {
			log.Printf("[ble] state=%s", st)
		}
	})
	blePeriph.OnConnect(func(conn *ble.StreamConn) {
		if linkMgr != nil {
			log.Println("[ble] central subscribed; attaching Noise XX BLE v2 session")
			linkMgr.AttachConn(conn, false, link.PrologueBLE)
		}
	})

	mygo.App.OnSecondInstance(func([]string, string) {
		if petWin != nil {
			petWin.Show()
			visible.Store(true)
		}
	})

	mygo.App.WhenReady(func() {
		mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)

		// Confirm startup for MyGo's automatic update rollback guard (plan §6.1).
		if rolled := mygo.Updater.RolledBack(); rolled != "" {
			log.Printf("[updates] previous version %s rolled back", rolled)
			updateMgr.SetRolledBack(rolled)
		}
		mygo.Updater.ConfirmStart()

		opts := mygo.WindowOptions{
			Title:           "DaTap",
			Frameless:       true,
			Transparent:     true,
			AlwaysOnTop:     true,
			SkipTaskbar:     true,
			DisableShadow:   true,
			DisableFocus:    true,
			DisableResize:   true,
			DisableMaximize: true,
			Width:           winW,
			Height:          winH,
			Content:         ui.View(petState.View),
		}
		displays := mygo.Screen.Displays()
		posX, posY, adjusted := app.ResolvePetPosition(settings.PosX, settings.PosY, winW, winH, displays)
		opts.Position = &mygo.Point{X: posX, Y: posY}
		if adjusted {
			settingsMu.Lock()
			px, py := posX, posY
			settings.PosX = &px
			settings.PosY = &py
			settingsMu.Unlock()
			saveSettings()
		}

		petWin = mygo.NewWindow(opts)
		petState.AttachWindow(petWin)
		log.Printf("[pet] window ready (%dx%d, pet=%s, inputRegion=%d rects)", winW, winH, initialPet.ID, petState.RegionCount())

		if migRes.Migrated {
			petState.SetHint("已升级到 DaTap 1.0，自定义宠物已保留（点击关闭提示）。", func() {
				petState.SetHint("", nil)
			})
		}

		petWin.OnMove(func() {
			x, y := petWin.Position()
			settingsMu.Lock()
			px, py := x, y
			settings.PosX = &px
			settings.PosY = &py
			if moveTimer != nil {
				moveTimer.Stop()
			}
			moveTimer = time.AfterFunc(400*time.Millisecond, saveSettings)
			settingsMu.Unlock()
		})

		h, err := platform.StartHook(ctx)
		if err != nil {
			log.Printf("[hook] failed to start: %v", err)
			msg := "键鼠监听启动失败，请重启应用或查看日志。"
			if runtime.GOOS == "darwin" {
				msg = "收不到键鼠事件：点击此处打开「输入监控」授权后重启。"
			}
			petState.SetHint(msg, func() { _ = platform.OpenInputSettings() })
		} else {
			hook = h
			log.Printf("[hook] started (permission=%v)", platform.HasInputPermission())
			if runtime.GOOS == "darwin" && !platform.HasInputPermission() {
				petState.SetHint("收不到键盘事件：点击此处打开「输入监控」授权后重启。", func() {
					_ = platform.OpenInputSettings()
				})
			}
			go input.Run(
				ctx,
				h.Events(),
				func() bool { return visible.Load() && petState.IsFollowing() },
				petState.OnInput,
			)
		}

		tc, err := app.NewTray(app.TrayActions{
			ToggleVisible: func() bool {
				if petWin == nil {
					return false
				}
				if visible.Load() {
					petWin.Hide()
					visible.Store(false)
				} else {
					petWin.Show()
					visible.Store(true)
				}
				return visible.Load()
			},
			IsVisible: func() bool { return visible.Load() },
			ToggleFollow: func() bool {
				next := !petState.IsFollowing()
				petState.SetFollowing(next)
				settingsMu.Lock()
				settings.Following = next
				settingsMu.Unlock()
				saveSettings()
				return next
			},
			IsFollowing:  func() bool { return petState.IsFollowing() },
			SelectPet:    selectPet,
			CurrentPetID: func() string { return petState.PetID() },
			CustomPets:   func() []string { return pets.ScanDir(petsDir) },
			SelectSize: func(pct int) {
				newW, newH := petview.DimensionsForPct(pct)
				if petWin != nil {
					x, y := petWin.Position()
					nx := x + curW - newW
					ny := y + curH - newH
					petWin.SetSize(newW, newH)
					petWin.SetPosition(nx, ny)
				}
				curW, curH = newW, newH
				petState.Resize(newW, newH)
				settingsMu.Lock()
				settings.SizePct = pct
				settingsMu.Unlock()
				saveSettings()
			},
			CurrentSizePct: func() int {
				settingsMu.Lock()
				defer settingsMu.Unlock()
				return settings.SizePct
			},
			ResetPosition: func() {
				dx, dy := app.DefaultPetPosition(curW, curH, mygo.Screen.Displays())
				if petWin != nil {
					petWin.SetPosition(dx, dy)
					petWin.Show()
					visible.Store(true)
				}
				settingsMu.Lock()
				px, py := dx, dy
				settings.PosX = &px
				settings.PosY = &py
				settingsMu.Unlock()
				saveSettings()
			},
			OpenWizard:  openWizard,
			OpenUpdates: openUpdates,
			OpenLink:    openLink,
			ToggleLink: func() {
				if linkMgr == nil {
					return
				}
				on := !linkMgr.View().Config.Enabled
				linkMgr.SetEnabled(on)
				if on {
					openLink()
				}
			},
			LinkMenuSummary: func() (bool, string, bool) {
				if linkMgr == nil {
					return false, "键鼠共享未初始化", false
				}
				en, st, can, _ := linkMgr.MenuSummary()
				return en, st, can
			},
			SwitchDevice: func() {
				if linkMgr != nil {
					linkMgr.ToggleControl()
				}
			},
			RefreshPets: func() {},
			OpenPetsFolder: func() {
				if err := mygo.Shell.OpenPath(petsDir); err != nil {
					log.Printf("[pets] open folder %s: %v", petsDir, err)
				}
			},
			ToggleAutostart: func() error {
				return mygo.App.SetOpenAtLogin(!mygo.App.OpenAtLogin())
			},
			IsAutostart: func() bool { return mygo.App.OpenAtLogin() },
			ToggleBLE: func() (bool, error) {
				if bleActive.Load() {
					blePeriph.Stop()
					return false, nil
				}
				if err := blePeriph.Start(); err != nil {
					return false, err
				}
				bleActive.Store(true)
				return true, nil
			},
			BLEActive:      func() bool { return bleActive.Load() },
			HasInputPerm:   platform.HasInputPermission,
			OpenInputPrefs: func() { _ = platform.OpenInputSettings() },
			HookStats: func() string {
				if hook == nil {
					return "事件统计：未启动（请授予输入监控权限）"
				}
				return hook.Stats().String()
			},
			RequestQuit: func() {
				if updateMgr.Installing() {
					return
				}
				wizardMu.Lock()
				w, ws := wizardWin, wizardState
				wizardMu.Unlock()
				if w != nil {
					w.Show()
					w.Focus()
					if ws != nil {
						ws.NotifyExitBlocked()
					}
					return
				}
				mygo.App.Quit()
			},
		})
		if err != nil {
			log.Printf("[tray] init failed: %v", err)
		}
		trayCtrl = tc

		// Background startup update check (matching 0.3.0).
		go updateMgr.Check(ctx)
	})

	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
		cancel()
		petState.Close()
		if linkMgr != nil {
			linkMgr.Shutdown()
		}
		if blePeriph != nil {
			blePeriph.Stop()
		}
		if hook != nil {
			hook.Close()
		}
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
