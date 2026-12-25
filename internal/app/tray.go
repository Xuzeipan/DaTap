package app

import (
	"fmt"
	"log"
	"runtime"

	"github.com/Xuzeipan/DaTap/assets"
	"github.com/Xuzeipan/DaTap/internal/pets"
	"github.com/Xuzeipan/DaTap/internal/ui/petview"
	"github.com/egoist/mygo"
)

// TrayActions wires tray menu actions back to the app controller.
type TrayActions struct {
	ToggleVisible   func() bool
	IsVisible       func() bool
	ToggleFollow    func() bool
	IsFollowing     func() bool
	SelectPet       func(id string)
	CurrentPetID    func() string
	CustomPets      func() []string
	SelectSize      func(pct int)
	CurrentSizePct  func() int
	ResetPosition   func()
	OpenWizard      func()
	OpenUpdates     func()
	OpenLink        func()
	ToggleLink      func()
	LinkMenuSummary func() (enabled bool, status string, canSwitch bool)
	SwitchDevice    func()
	RefreshPets     func()
	OpenPetsFolder  func()
	ToggleAutostart func() error
	IsAutostart     func() bool
	ToggleBLE       func() (bool, error)
	BLEActive       func() bool
	HasInputPerm    func() bool
	OpenInputPrefs  func()
	HookStats       func() string
	RequestQuit     func()
}

// TrayController wraps a MyGo tray icon and supports rebuilding its menu on state changes.
type TrayController struct {
	tray      *mygo.Tray
	buildMenu func() *mygo.Menu
}

// Refresh rebuilds and updates the tray menu with latest state.
func (c *TrayController) Refresh() {
	if c != nil && c.tray != nil {
		c.tray.SetMenu(c.buildMenu())
	}
}

// NewTray creates the menu-bar / system-tray icon and menu.
func NewTray(actions TrayActions) (*TrayController, error) {
	iconDark, err := assets.FS.ReadFile("tray.png")
	if err != nil {
		return nil, fmt.Errorf("read tray icon: %w", err)
	}
	iconLight, err := assets.FS.ReadFile("tray-white.png")
	if err != nil {
		iconLight = iconDark
	}

	ctrl := &TrayController{}
	buildMenu := func() *mygo.Menu {
		visLabel := "隐藏宠物"
		if actions.IsVisible != nil && !actions.IsVisible() {
			visLabel = "显示宠物"
		}

		following := true
		if actions.IsFollowing != nil {
			following = actions.IsFollowing()
		}

		curPet := pets.BuiltinDefault
		if actions.CurrentPetID != nil {
			curPet = actions.CurrentPetID()
		}

		var petItems []*mygo.MenuItem
		for _, b := range pets.Builtins {
			id := b.ID
			petItems = append(petItems, &mygo.MenuItem{
				ID:      "pet:" + id,
				Type:    mygo.MenuItemRadio,
				Label:   b.Label,
				Checked: curPet == id,
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if actions.SelectPet != nil {
						actions.SelectPet(id)
					}
					ctrl.Refresh()
				},
			})
		}
		if actions.CustomPets != nil {
			custom := actions.CustomPets()
			if len(custom) > 0 {
				petItems = append(petItems, mygo.Separator())
				for _, cid := range custom {
					id := cid
					petItems = append(petItems, &mygo.MenuItem{
						ID:      "pet:" + id,
						Type:    mygo.MenuItemRadio,
						Label:   id,
						Checked: curPet == id,
						Click: func(*mygo.MenuItem, *mygo.Window) {
							if actions.SelectPet != nil {
								actions.SelectPet(id)
							}
							ctrl.Refresh()
						},
					})
				}
			}
		}

		curSize := 80
		if actions.CurrentSizePct != nil {
			curSize = actions.CurrentSizePct()
		}
		var sizeItems []*mygo.MenuItem
		for _, preset := range petview.SizePresets {
			pct := preset.Pct
			sizeItems = append(sizeItems, &mygo.MenuItem{
				ID:      fmt.Sprintf("size:%d", pct),
				Type:    mygo.MenuItemRadio,
				Label:   preset.Label,
				Checked: curSize == pct,
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if actions.SelectSize != nil {
						actions.SelectSize(pct)
					}
					ctrl.Refresh()
				},
			})
		}

		autostartOn := false
		if actions.IsAutostart != nil {
			autostartOn = actions.IsAutostart()
		}

		bleLabel := "BLE 广播：关闭"
		if actions.BLEActive != nil && actions.BLEActive() {
			bleLabel = "BLE 广播：已开启"
		}

		statsLabel := "事件统计：—"
		if actions.HookStats != nil {
			statsLabel = actions.HookStats()
		}

		linkEnabled, linkStatus, canSwitch := false, "键鼠共享已关闭", false
		if actions.LinkMenuSummary != nil {
			linkEnabled, linkStatus, canSwitch = actions.LinkMenuSummary()
		}

		items := []*mygo.MenuItem{
			{
				ID:    "open-link",
				Label: "设备互联…",
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if actions.OpenLink != nil {
						actions.OpenLink()
					}
				},
			},
			{
				ID:      "toggle-link",
				Type:    mygo.MenuItemCheckbox,
				Label:   "键鼠共享",
				Checked: linkEnabled,
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if actions.ToggleLink != nil {
						actions.ToggleLink()
					}
					ctrl.Refresh()
				},
			},
			{
				ID:    "link-status",
				Label: linkStatus,
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if actions.OpenLink != nil {
						actions.OpenLink()
					}
				},
			},
			{
				ID:       "switch-device",
				Label:    "切换控制设备",
				Disabled: !canSwitch,
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if actions.SwitchDevice != nil {
						actions.SwitchDevice()
					}
				},
			},
			mygo.Separator(),
			{
				ID:    "toggle-visible",
				Label: visLabel,
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if actions.ToggleVisible != nil {
						actions.ToggleVisible()
					}
					ctrl.Refresh()
				},
			},
			{
				ID:      "toggle-follow",
				Type:    mygo.MenuItemCheckbox,
				Label:   "跟随键鼠",
				Checked: following,
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if actions.ToggleFollow != nil {
						actions.ToggleFollow()
					}
					ctrl.Refresh()
				},
			},
			mygo.Separator(),
			{
				ID:      "size-submenu",
				Label:   "宠物大小",
				Submenu: sizeItems,
			},
			{
				ID:    "reset-position",
				Label: "重置宠物位置",
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if actions.ResetPosition != nil {
						actions.ResetPosition()
					}
				},
			},
			{
				ID:      "pet-submenu",
				Label:   "切换宠物",
				Submenu: petItems,
			},
			{
				ID:    "open-wizard",
				Label: "创建宠物向导…",
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if actions.OpenWizard != nil {
						actions.OpenWizard()
					}
				},
			},
			{
				ID:    "open-updates",
				Label: "关于 DaTap / 检查更新…",
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if actions.OpenUpdates != nil {
						actions.OpenUpdates()
					}
				},
			},
			{
				ID:    "refresh-pets",
				Label: "刷新宠物列表",
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if actions.RefreshPets != nil {
						actions.RefreshPets()
					}
					ctrl.Refresh()
				},
			},
			{
				ID:    "open-pets-folder",
				Label: "打开宠物文件夹",
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if actions.OpenPetsFolder != nil {
						actions.OpenPetsFolder()
					}
				},
			},
			mygo.Separator(),
			{
				ID:      "autostart",
				Type:    mygo.MenuItemCheckbox,
				Label:   "开机自启",
				Checked: autostartOn,
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if actions.ToggleAutostart != nil {
						if err := actions.ToggleAutostart(); err != nil {
							log.Printf("[autostart] toggle failed: %v", err)
						}
					}
					ctrl.Refresh()
				},
			},
		}

		if runtime.GOOS == "darwin" {
			permLabel := "输入监控授权指引…（已授权）"
			if actions.HasInputPerm != nil && !actions.HasInputPerm() {
				permLabel = "输入监控授权指引…（未授权）"
			}
			items = append(items, &mygo.MenuItem{
				ID:    "input-perm",
				Label: permLabel,
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if actions.OpenInputPrefs != nil {
						actions.OpenInputPrefs()
					}
				},
			})
		}

		items = append(items,
			&mygo.MenuItem{
				ID:       "hook-stats",
				Label:    statsLabel,
				Disabled: true,
			},
			&mygo.MenuItem{
				ID:    "toggle-ble",
				Label: bleLabel,
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if actions.ToggleBLE != nil {
						if _, err := actions.ToggleBLE(); err != nil {
							log.Printf("ble toggle error: %v", err)
						}
					}
					ctrl.Refresh()
				},
			},
			mygo.Separator(),
			&mygo.MenuItem{
				ID:    "quit",
				Label: "退出",
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if actions.RequestQuit != nil {
						actions.RequestQuit()
					} else {
						mygo.App.Quit()
					}
				},
			},
		)

		return mygo.NewMenu(items)
	}

	ctrl.buildMenu = buildMenu
	isMac := runtime.GOOS == "darwin"
	tray, err := mygo.NewTray(mygo.TrayOptions{
		Icon:           iconDark,
		IconIsTemplate: isMac,
		ToolTip:        "DaTap",
		Menu:           buildMenu(),
	})
	if err != nil {
		return nil, err
	}
	if !isMac {
		applyWinIcon := func() {
			if tray.Dark() {
				_ = tray.SetIcon(iconLight, false)
			} else {
				_ = tray.SetIcon(iconDark, false)
			}
		}
		applyWinIcon()
		tray.OnAppearanceChange(applyWinIcon)
	}
	ctrl.tray = tray
	return ctrl, nil
}
