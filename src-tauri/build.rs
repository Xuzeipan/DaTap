fn main() {
    if std::env::var("CARGO_CFG_TARGET_OS").unwrap() == "macos" {
        let source = "src/link/ble/peripheral.m";
        println!("cargo:rerun-if-changed={source}");
        cc::Build::new()
            .file(source)
            .flag("-fobjc-arc")
            .flag("-fblocks")
            .compile("datap_ble");
        println!("cargo:rustc-link-lib=framework=CoreBluetooth");
        println!("cargo:rustc-link-lib=framework=Foundation");
    }
    tauri_build::try_build(tauri_build::Attributes::new().app_manifest(
        tauri_build::AppManifest::new().commands(&[
            "link_action",
            "link_status",
            "load_pet",
            "save_pet_pack",
            "listener_error",
            "check_input_permission",
            "open_input_settings",
            "confirm_wizard_close",
            "update_status",
            "check_updates",
            "download_update",
            "install_update",
        ]),
    ))
    .expect("build permissions");
}
