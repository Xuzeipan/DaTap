use serde::Serialize;
use std::{sync::Mutex, time::Duration};
use tauri::{AppHandle, Emitter, Manager, WebviewUrl, WebviewWindow, WebviewWindowBuilder};
use tauri_plugin_updater::{Update, UpdaterExt};

#[derive(Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Status {
    current: String,
    latest: Option<String>,
    notes: String,
    phase: String,
    downloaded: u64,
    total: Option<u64>,
    error: Option<String>,
}

pub struct Updates(Mutex<Inner>);
struct Inner {
    status: Status,
    update: Option<Update>,
    bytes: Option<Vec<u8>>,
}
impl Updates {
    pub fn new(version: String) -> Self {
        Self(Mutex::new(Inner {
            status: Status {
                current: version,
                latest: None,
                notes: String::new(),
                phase: "idle".into(),
                downloaded: 0,
                total: None,
                error: None,
            },
            update: None,
            bytes: None,
        }))
    }
}
impl Inner {
    fn begin_check(&mut self) -> bool {
        if busy(&self.status.phase) || self.bytes.is_some() {
            return false;
        }
        self.status.phase = "checking".into();
        self.status.error = None;
        true
    }
}

fn busy(phase: &str) -> bool {
    matches!(phase, "checking" | "downloading" | "installing")
}
fn change(app: &AppHandle, f: impl FnOnce(&mut Inner)) {
    let state = app.state::<Updates>();
    let mut inner = state.0.lock().unwrap();
    f(&mut inner);
    let _ = app.emit_to("updates", "update-status", &inner.status);
}
fn allowed(window: &WebviewWindow) -> Result<(), String> {
    if window.label() == "updates" {
        Ok(())
    } else {
        Err("此操作仅供更新窗口使用".into())
    }
}
fn fail(app: &AppHandle, error: String) {
    change(app, |s| {
        s.status.phase = if s.bytes.is_some() {
            "ready"
        } else if s.update.is_some() {
            "available"
        } else {
            "error"
        }
        .into();
        s.status.error = Some(error);
    });
}
pub fn open(app: &AppHandle) -> tauri::Result<()> {
    if let Some(w) = app.get_webview_window("updates") {
        w.show()?;
        w.set_focus()?;
    } else {
        WebviewWindowBuilder::new(app, "updates", WebviewUrl::App("updates.html".into()))
            .title("关于 DaTap · 软件更新")
            .inner_size(460.0, 520.0)
            .min_inner_size(380.0, 440.0)
            .resizable(true)
            .center()
            .build()?;
    }
    Ok(())
}
#[tauri::command]
pub fn update_status(
    window: WebviewWindow,
    state: tauri::State<Updates>,
) -> Result<Status, String> {
    allowed(&window)?;
    Ok(state.0.lock().unwrap().status.clone())
}
#[tauri::command]
pub async fn check_updates(window: WebviewWindow, app: AppHandle) -> Result<(), String> {
    allowed(&window)?;
    check(app).await;
    Ok(())
}
pub async fn check(app: AppHandle) {
    {
        let state = app.state::<Updates>();
        let mut s = state.0.lock().unwrap();
        if !s.begin_check() {
            return;
        }
        let _ = app.emit_to("updates", "update-status", &s.status);
    }
    let result = match app
        .updater_builder()
        .timeout(Duration::from_secs(20))
        .build()
    {
        Ok(updater) => updater.check().await,
        Err(e) => {
            fail(&app, format!("无法初始化更新：{e}"));
            return;
        }
    };
    match result {
        Ok(update) => change(&app, |s| {
            s.status.latest = update.as_ref().map(|u| u.version.clone());
            s.status.notes = update
                .as_ref()
                .and_then(|u| u.body.clone())
                .unwrap_or_default();
            s.status.phase = if update.is_some() {
                "available"
            } else {
                "current"
            }
            .into();
            s.update = update;
        }),
        Err(e) => fail(
            &app,
            format!("检查失败，请检查网络后重试。更新源可能尚未发布或未开放对象读取：{e}"),
        ),
    }
}
#[tauri::command]
pub async fn download_update(window: WebviewWindow, app: AppHandle) -> Result<(), String> {
    allowed(&window)?;
    let update = {
        let state = app.state::<Updates>();
        let mut s = state.0.lock().unwrap();
        if busy(&s.status.phase) || s.bytes.is_some() {
            return Err("已有更新任务正在进行".into());
        }
        let mut update = s.update.clone().ok_or("请先检查更新")?;
        update.timeout = Some(Duration::from_secs(300));
        s.status.phase = "downloading".into();
        s.status.downloaded = 0;
        s.status.total = None;
        s.status.error = None;
        let _ = app.emit_to("updates", "update-status", &s.status);
        update
    };
    let result = update
        .download(
            |chunk, total| {
                change(&app, |s| {
                    s.status.downloaded += chunk as u64;
                    s.status.total = total;
                });
            },
            || {},
        )
        .await;
    match result {
        Ok(bytes) => change(&app, |s| {
            s.bytes = Some(bytes);
            s.status.phase = "ready".into();
        }),
        Err(e) => fail(&app, format!("下载或签名验证失败，可重试：{e}")),
    }
    Ok(())
}
#[tauri::command]
pub async fn install_update(window: WebviewWindow, app: AppHandle) -> Result<(), String> {
    allowed(&window)?;
    let (update, bytes) = {
        let state = app.state::<Updates>();
        let mut s = state.0.lock().unwrap();
        if busy(&s.status.phase) {
            return Err("已有更新任务正在进行".into());
        }
        if app.get_webview_window("wizard").is_some() {
            s.status.error = Some("请先在宠物向导中保存作品并关闭向导，再安装更新。".into());
            let _ = app.emit_to("updates", "update-status", &s.status);
            return Ok(());
        }
        let update = s.update.clone().ok_or("没有待安装更新")?;
        let bytes = s.bytes.take().ok_or("请先下载更新")?;
        s.status.phase = "installing".into();
        s.status.error = None;
        let _ = app.emit_to("updates", "update-status", &s.status);
        (update, bytes)
    };
    match update.install(&bytes) {
        Ok(()) => app.restart(),
        Err(e) => {
            change(&app, |s| s.bytes = Some(bytes));
            fail(&app, format!("安装失败，请重试或手动安装：{e}"));
        }
    }
    Ok(())
}
pub fn with_wizard(app: &AppHandle, open: impl FnOnce()) {
    let state = app.state::<Updates>();
    let inner = state.0.lock().unwrap();
    if inner.status.phase != "installing" {
        open();
    }
}

pub fn installing(app: &AppHandle) -> bool {
    app.state::<Updates>().0.lock().unwrap().status.phase == "installing"
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn concurrent_checks_start_only_one_task() {
        let state = std::sync::Arc::new(Updates::new("0.1.0".into()));
        let threads: Vec<_> = (0..16)
            .map(|_| {
                let state = state.clone();
                std::thread::spawn(move || state.0.lock().unwrap().begin_check() as u32)
            })
            .collect();
        assert_eq!(
            threads.into_iter().map(|t| t.join().unwrap()).sum::<u32>(),
            1
        );
    }
    #[test]
    fn checking_cannot_discard_a_download_or_interrupt_installation() {
        let state = Updates::new("0.1.0".into());
        let mut inner = state.0.lock().unwrap();
        inner.bytes = Some(vec![1, 2, 3]);
        inner.status.phase = "ready".into();
        assert!(!inner.begin_check());
        assert_eq!(inner.bytes.as_deref(), Some([1, 2, 3].as_slice()));
        assert_eq!(inner.status.phase, "ready");
        inner.bytes = None;
        for phase in ["installing", "downloading"] {
            inner.status.phase = phase.into();
            assert!(!inner.begin_check());
            assert_eq!(inner.status.phase, phase);
        }
        inner.status.phase = "error".into();
        inner.status.error = Some("offline".into());
        assert!(inner.begin_check());
        assert_eq!(inner.status.error, None);
    }
}
