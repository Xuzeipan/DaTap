package updates

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/egoist/mygo"
)

// Phase represents the lifecycle state of the updater.
type Phase string

const (
	PhaseIdle        Phase = "idle"
	PhaseChecking    Phase = "checking"
	PhaseAvailable   Phase = "available"
	PhaseCurrent     Phase = "current"
	PhaseDownloading Phase = "downloading"
	PhaseReady       Phase = "ready"
	PhaseInstalling  Phase = "installing"
	PhaseError       Phase = "error"
)

// Status is a snapshot of the updater's UI state.
type Status struct {
	Current    string
	Latest     string
	Notes      string
	Phase      Phase
	Downloaded int64
	Total      int64
	Error      string
	RolledBack string
}

// Backend abstracts mygo.Updater so the state machine can be unit-tested without network.
type Backend interface {
	Enabled() bool
	Check(ctx context.Context) (Candidate, error)
	Relaunch()
}

// Candidate represents a downloadable & installable update.
type Candidate interface {
	Version() string
	Notes() string
	Install(ctx context.Context, progress func(downloaded, total int64)) error
}

type mygoCandidate struct{ up *mygo.Update }

func (c mygoCandidate) Version() string { return c.up.Version }
func (c mygoCandidate) Notes() string   { return c.up.Notes }
func (c mygoCandidate) Install(ctx context.Context, progress func(downloaded, total int64)) error {
	return c.up.Install(ctx, progress)
}

// MyGoBackend delegates to mygo.Updater and mygo.App.Relaunch.
type MyGoBackend struct{}

func (MyGoBackend) Enabled() bool { return mygo.Updater.Enabled() }
func (MyGoBackend) Check(ctx context.Context) (Candidate, error) {
	up, err := mygo.Updater.Check(ctx)
	if err != nil || up == nil {
		return nil, err
	}
	return mygoCandidate{up: up}, nil
}
func (MyGoBackend) Relaunch() { mygo.App.Relaunch() }

// Manager coordinates checking, installing, and mutual exclusion with the wizard window.
type Manager struct {
	mu           sync.Mutex
	status       Status
	candidate    Candidate
	backend      Backend
	isWizardOpen func() bool
	listeners    map[int]func(Status)
	nextListener int
}

// NewManager creates an updater Manager with the given current version and backend.
func NewManager(currentVersion string, backend Backend, isWizardOpen func() bool) *Manager {
	if backend == nil {
		backend = MyGoBackend{}
	}
	return &Manager{
		status: Status{
			Current: currentVersion,
			Phase:   PhaseIdle,
		},
		backend:      backend,
		isWizardOpen: isWizardOpen,
		listeners:    make(map[int]func(Status)),
	}
}

// SetRolledBack records a rollback version detected at startup.
func (m *Manager) SetRolledBack(version string) {
	if version == "" {
		return
	}
	m.change(func() {
		m.status.RolledBack = version
	})
}

// Subscribe registers a callback invoked whenever Status changes. Returns an unsubscribe func.
func (m *Manager) Subscribe(fn func(Status)) func() {
	m.mu.Lock()
	id := m.nextListener
	m.nextListener++
	m.listeners[id] = fn
	snap := m.status
	m.mu.Unlock()
	if fn != nil {
		fn(snap)
	}
	return func() {
		m.mu.Lock()
		delete(m.listeners, id)
		m.mu.Unlock()
	}
}

// Status returns a snapshot of the current update state.
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status
}

// Installing reports whether an update installation is currently in progress.
func (m *Manager) Installing() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status.Phase == PhaseInstalling || m.status.Phase == PhaseDownloading
}

// WithWizard runs open only if an update installation is not in progress.
func (m *Manager) WithWizard(open func()) bool {
	m.mu.Lock()
	busy := m.status.Phase == PhaseInstalling
	m.mu.Unlock()
	if busy {
		return false
	}
	if open != nil {
		open()
	}
	return true
}

func isBusy(p Phase) bool {
	return p == PhaseChecking || p == PhaseDownloading || p == PhaseInstalling
}

func (m *Manager) beginCheck() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if isBusy(m.status.Phase) || m.status.Phase == PhaseReady {
		return false
	}
	m.status.Phase = PhaseChecking
	m.status.Error = ""
	m.notifyLocked()
	return true
}

// Check queries the update source for a newer version.
func (m *Manager) Check(ctx context.Context) {
	if !m.beginCheck() {
		return
	}
	if !m.backend.Enabled() {
		m.fail("当前开发构建未启用自动更新（需通过 mygo build 打包并配置更新密钥）。")
		return
	}
	checkCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	cand, err := m.backend.Check(checkCtx)
	if err != nil {
		m.fail(fmt.Sprintf("检查失败，请检查网络后重试。更新源可能尚未发布或未开放对象读取：%v", err))
		return
	}
	m.change(func() {
		m.candidate = cand
		if cand != nil {
			m.status.Latest = cand.Version()
			m.status.Notes = cand.Notes()
			m.status.Phase = PhaseAvailable
		} else {
			m.status.Latest = ""
			m.status.Notes = ""
			m.status.Phase = PhaseCurrent
		}
		m.status.Error = ""
	})
}

// Install downloads, verifies, installs the available update, and relaunches the app.
// Refuses to proceed if the pet creation wizard is currently open.
func (m *Manager) Install(ctx context.Context) error {
	m.mu.Lock()
	if isBusy(m.status.Phase) {
		m.mu.Unlock()
		return errors.New("已有更新任务正在进行")
	}
	if m.isWizardOpen != nil && m.isWizardOpen() {
		m.status.Error = "请先在宠物向导中保存作品并关闭向导，再安装更新。"
		m.notifyLocked()
		m.mu.Unlock()
		return nil
	}
	cand := m.candidate
	if cand == nil {
		m.mu.Unlock()
		return errors.New("请先检查更新")
	}
	m.status.Phase = PhaseDownloading
	m.status.Downloaded = 0
	m.status.Total = 0
	m.status.Error = ""
	m.notifyLocked()
	m.mu.Unlock()

	installCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	err := cand.Install(installCtx, func(downloaded, total int64) {
		m.change(func() {
			m.status.Downloaded = downloaded
			m.status.Total = total
			if total > 0 && downloaded >= total {
				m.status.Phase = PhaseInstalling
			}
		})
	})
	if err != nil {
		m.fail(fmt.Sprintf("下载、验签或安装失败，可重试：%v", err))
		return err
	}

	m.change(func() {
		m.status.Phase = PhaseInstalling
		m.status.Error = ""
	})
	m.backend.Relaunch()
	return nil
}

func (m *Manager) fail(msg string) {
	m.change(func() {
		if m.candidate != nil {
			m.status.Phase = PhaseAvailable
		} else {
			m.status.Phase = PhaseError
		}
		m.status.Error = msg
	})
}

func (m *Manager) change(fn func()) {
	m.mu.Lock()
	fn()
	m.notifyLocked()
	m.mu.Unlock()
}

func (m *Manager) notifyLocked() {
	snap := m.status
	for _, fn := range m.listeners {
		if fn != nil {
			fn(snap)
		}
	}
}
