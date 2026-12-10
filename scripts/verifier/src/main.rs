use base64::{engine::general_purpose::STANDARD, Engine};
use minisign_verify::{PublicKey, Signature};
use std::{env, fs};

fn verify() -> Result<(), Box<dyn std::error::Error>> {
    let args: Vec<String> = env::args().collect();
    if args.len() != 5 {
        return Err("usage: verifier config artifact signature version".into());
    }
    let config: serde_json::Value = serde_json::from_slice(&fs::read(&args[1])?)?;
    let public = String::from_utf8(
        STANDARD.decode(
            config["plugins"]["updater"]["pubkey"]
                .as_str()
                .ok_or("missing public key")?,
        )?,
    )?;
    let signature = String::from_utf8(STANDARD.decode(fs::read_to_string(&args[3])?.trim())?)?;
    let key = PublicKey::decode(&public)?;
    let signature = Signature::decode(&signature)?;
    key.verify(&fs::read(&args[2])?, &signature, false)?;
    let version = signature
        .trusted_comment()
        .split('\t')
        .find_map(|s| s.strip_prefix("version:"));
    if version != Some(args[4].as_str()) {
        return Err("signed version mismatch or missing version".into());
    }
    Ok(())
}
fn main() {
    if let Err(error) = verify() {
        eprintln!("Signature rejected: {error}");
        std::process::exit(1);
    }
}
