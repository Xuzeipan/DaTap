package pets

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/png"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	_ "golang.org/x/image/webp"
)

const (
	BuiltinPrefix  = "__builtin__:"
	BuiltinDefault = "__builtin__:default"

	MaxImageBytes = 4 * 1024 * 1024  // 4 MB per image
	MaxTotalBytes = 24 * 1024 * 1024 // 24 MB total per pack
	MaxKeyFrames  = 16
)

// BuiltinPet describes a pet pack bundled inside the binary.
type BuiltinPet struct {
	ID    string
	Slug  string
	Label string
}

// Builtins lists all built-in pets in tray display order.
var Builtins = []BuiltinPet{
	{ID: "__builtin__:default", Slug: "default", Label: "默认 · 小黑影猫"},
	{ID: "__builtin__:ggbond", Slug: "ggbond", Label: "默认 · 猪猪侠"},
}

// Manifest matches DaTap 0.3.0's manifest.json schema for both desk and classic packs.
type Manifest struct {
	Name           string        `json:"name,omitempty"`
	Mode           string        `json:"mode,omitempty"`
	States         *States       `json:"states,omitempty"`
	Desk           *DeskAssets   `json:"desk,omitempty"`
	Keyboard       *KeyboardQuad `json:"keyboard,omitempty"`
	Mouse          *MouseCfg     `json:"mouse,omitempty"`
	KeyHoldMs      int           `json:"keyHoldMs,omitempty"`
	IdleToSleepSec int           `json:"idleToSleepSec,omitempty"`
}

// KeyboardQuad defines the 3 calibration points (in 420×315 logical space)
// used to affine-transform the backlit keyboard overlay.
type KeyboardQuad struct {
	Esc       [2]float64 `json:"esc"`
	Backspace [2]float64 `json:"backspace"`
	LCtrl     [2]float64 `json:"lctrl"`
}

// States defines poses for classic pet packs.
type States struct {
	Idle  string   `json:"idle"`
	Key   []string `json:"key"`
	Mouse string   `json:"mouse"`
	Sleep string   `json:"sleep,omitempty"`
}

// DeskAssets defines poses for 3D desk-view pet packs.
type DeskAssets struct {
	Body       string `json:"body"`
	TapLeft    string `json:"tapLeft,omitempty"`
	TapRight   string `json:"tapRight,omitempty"`
	MouseLeft  string `json:"mouseLeft,omitempty"`
	MouseRight string `json:"mouseRight,omitempty"`
	Sleep      string `json:"sleep,omitempty"`
	MousePaw   string `json:"mousePaw,omitempty"`
	KeyPaw     string `json:"keyPaw,omitempty"`
}

// MouseCfg controls classic mode pointer-following offset and tilt.
type MouseCfg struct {
	MaxOffsetPx float64 `json:"maxOffsetPx,omitempty"`
	MaxTiltDeg  float64 `json:"maxTiltDeg,omitempty"`
}

// IsDesk reports whether this manifest uses desk mode.
func (m *Manifest) IsDesk() bool {
	return m != nil && m.Mode == "desk" && m.Desk != nil
}

// EffectiveKeyHoldMs returns the key hold duration in ms with mode-appropriate defaults.
func (m *Manifest) EffectiveKeyHoldMs() int {
	if m != nil && m.KeyHoldMs > 0 {
		return m.KeyHoldMs
	}
	if m.IsDesk() {
		return 110
	}
	return 120
}

// EffectiveIdleToSleepSec returns the idle sleep timeout in seconds (default 60s).
func (m *Manifest) EffectiveIdleToSleepSec() int {
	if m != nil && m.IdleToSleepSec > 0 {
		return m.IdleToSleepSec
	}
	return 60
}

// Validate checks manifest completeness and constraints.
func (m *Manifest) Validate() error {
	if m == nil {
		return errors.New("manifest is nil")
	}
	if m.Mode == "desk" {
		if m.Desk == nil || strings.TrimSpace(m.Desk.Body) == "" {
			return errors.New("desk 模式缺少 desk.body 素材配置")
		}
		return nil
	}
	if m.States == nil {
		return errors.New("manifest 缺少 states 配置")
	}
	if strings.TrimSpace(m.States.Idle) == "" || strings.TrimSpace(m.States.Mouse) == "" {
		return errors.New("manifest 缺少 states.idle 或 states.mouse")
	}
	if n := len(m.States.Key); n == 0 || n > MaxKeyFrames {
		return fmt.Errorf("states.key 需要 1~%d 张图", MaxKeyFrames)
	}
	return nil
}

// Files returns the deduplicated list of image filenames referenced by the manifest.
func (m *Manifest) Files() []string {
	var out []string
	seen := make(map[string]struct{})
	add := func(f string) {
		if f == "" {
			return
		}
		if _, ok := seen[f]; !ok {
			seen[f] = struct{}{}
			out = append(out, f)
		}
	}
	if m.Desk != nil {
		add(m.Desk.Body)
		add(m.Desk.TapLeft)
		add(m.Desk.TapRight)
		add(m.Desk.MouseLeft)
		add(m.Desk.MouseRight)
		add(m.Desk.MousePaw)
		add(m.Desk.KeyPaw)
		add(m.Desk.Sleep)
	}
	if m.States != nil {
		add(m.States.Idle)
		add(m.States.Mouse)
		for _, k := range m.States.Key {
			add(k)
		}
		add(m.States.Sleep)
	}
	return out
}

// LoadedPet contains a validated manifest and all decoded sprite images.
type LoadedPet struct {
	ID       string
	Manifest Manifest
	Images   map[string]image.Image
}

// ValidName returns true if s is a safe single-segment filename (no path
// separators, no drive colons, not starting with '.', and not '.' or '..').
func ValidName(s string) bool {
	if s == "" || s == "." || s == ".." || strings.HasPrefix(s, ".") {
		return false
	}
	if strings.ContainsAny(s, `/\:`) {
		return false
	}
	return filepath.Base(s) == s
}

// SafeJoin resolves base/name and ensures the canonical path stays strictly inside base.
func SafeJoin(base, name string) (string, error) {
	if !ValidName(name) {
		return "", fmt.Errorf("非法文件名：%s", name)
	}
	realBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		return "", err
	}
	realBase, err = filepath.Abs(realBase)
	if err != nil {
		return "", err
	}
	joined := filepath.Join(realBase, name)
	realTarget, err := filepath.EvalSymlinks(joined)
	if err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	realTarget, err = filepath.Abs(realTarget)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(realBase, realTarget)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("路径越界：%s", name)
	}
	return realTarget, nil
}

func checkImageExt(file string) error {
	ext := strings.ToLower(filepath.Ext(file))
	if ext != ".png" && ext != ".webp" {
		return fmt.Errorf("只支持 png / webp：%s", file)
	}
	return nil
}

// BuiltinSlug extracts the built-in pet slug from an ID (e.g. "__builtin__:default" -> "default").
func BuiltinSlug(id string) (string, bool) {
	if id == "__builtin__" {
		return "default", true
	}
	if !strings.HasPrefix(id, BuiltinPrefix) {
		return "", false
	}
	slug := strings.TrimPrefix(id, BuiltinPrefix)
	if !ValidName(slug) {
		return "", false
	}
	return slug, true
}

// ScanDir returns sorted custom pet IDs found inside petsDir.
func ScanDir(petsDir string) []string {
	entries, err := os.ReadDir(petsDir)
	if err != nil {
		return nil
	}
	var ids []string
	for _, e := range entries {
		name := e.Name()
		if !ValidName(name) || strings.HasPrefix(name, "__") {
			continue
		}
		manifestPath := filepath.Join(petsDir, name, "manifest.json")
		if st, err := os.Stat(manifestPath); err == nil && !st.IsDir() {
			ids = append(ids, name)
		}
	}
	sort.Strings(ids)
	return ids
}

// Load loads either a built-in pet (from builtinFS under "pets/<slug>/") or a
// custom pet from petsDir/<id>/.
func Load(id string, petsDir string, builtinFS fs.FS) (*LoadedPet, error) {
	if slug, ok := BuiltinSlug(id); ok {
		return loadBuiltin(id, slug, builtinFS)
	}
	return loadCustom(id, petsDir)
}

func loadBuiltin(id, slug string, fsys fs.FS) (*LoadedPet, error) {
	if fsys == nil {
		return nil, errors.New("builtin filesystem is nil")
	}
	base := path.Join("pets", slug)
	raw, err := fs.ReadFile(fsys, path.Join(base, "manifest.json"))
	if err != nil {
		return nil, fmt.Errorf("read builtin manifest %s: %w", slug, err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("parse builtin manifest %s: %w", slug, err)
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}

	imgs := make(map[string]image.Image)
	for _, f := range m.Files() {
		if !ValidName(f) {
			return nil, fmt.Errorf("非法文件名：%s", f)
		}
		if err := checkImageExt(f); err != nil {
			return nil, err
		}
		b, err := fs.ReadFile(fsys, path.Join(base, f))
		if err != nil {
			return nil, fmt.Errorf("read builtin image %s/%s: %w", slug, f, err)
		}
		img, _, err := image.Decode(bytes.NewReader(b))
		if err != nil {
			return nil, fmt.Errorf("decode builtin image %s/%s: %w", slug, f, err)
		}
		imgs[f] = img
	}
	return &LoadedPet{ID: id, Manifest: m, Images: imgs}, nil
}

func loadCustom(id, petsDir string) (*LoadedPet, error) {
	if !ValidName(id) || strings.HasPrefix(id, "__") {
		return nil, fmt.Errorf("invalid pet id: %q", id)
	}
	if err := os.MkdirAll(petsDir, 0o755); err != nil {
		return nil, err
	}
	dir, err := SafeJoin(petsDir, id)
	if err != nil {
		return nil, err
	}
	manifestPath, err := SafeJoin(dir, "manifest.json")
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("manifest.json 格式错误：%w", err)
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}

	imgs := make(map[string]image.Image)
	var total int64
	for _, f := range m.Files() {
		if err := checkImageExt(f); err != nil {
			return nil, err
		}
		imgPath, err := SafeJoin(dir, f)
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(imgPath)
		if err != nil {
			return nil, err
		}
		if info.Size() > MaxImageBytes {
			return nil, fmt.Errorf("图片超过 4 MB：%s", f)
		}
		total += info.Size()
		if total > MaxTotalBytes {
			return nil, errors.New("宠物包图片合计超过 24 MB")
		}
		b, err := os.ReadFile(imgPath)
		if err != nil {
			return nil, err
		}
		img, _, err := image.Decode(bytes.NewReader(b))
		if err != nil {
			return nil, fmt.Errorf("图片解码失败 %s: %w", f, err)
		}
		imgs[f] = img
	}
	return &LoadedPet{ID: id, Manifest: m, Images: imgs}, nil
}

// Save writes a custom pet pack to petsDir/<id>/ after validating names,
// manifest structure, extensions, and size limits.
func Save(id, petsDir string, m Manifest, images map[string][]byte) error {
	if !ValidName(id) || strings.HasPrefix(id, "__") {
		return errors.New("宠物 ID 只能包含普通文件名字符，且不能以 . 或 __ 开头")
	}
	if err := m.Validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(petsDir, 0o755); err != nil {
		return err
	}
	targetDir := filepath.Join(petsDir, id)
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return err
	}
	dir, err := SafeJoin(petsDir, id)
	if err != nil {
		return err
	}

	var total int64
	for _, f := range m.Files() {
		if !ValidName(f) {
			return fmt.Errorf("非法图片文件名：%s", f)
		}
		if err := checkImageExt(f); err != nil {
			return err
		}
		data, ok := images[f]
		if !ok || len(data) == 0 {
			return fmt.Errorf("缺少图片数据：%s", f)
		}
		if int64(len(data)) > MaxImageBytes {
			return fmt.Errorf("图片超过 4 MB：%s", f)
		}
		total += int64(len(data))
		if total > MaxTotalBytes {
			return errors.New("宠物包图片合计超过 24 MB")
		}
		if err := os.WriteFile(filepath.Join(dir, f), data, 0o644); err != nil {
			return fmt.Errorf("写入失败 %s: %w", f, err)
		}
	}

	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化 manifest 失败：%w", err)
	}
	return os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o644)
}
