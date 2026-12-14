use super::*;
use sha2::{Digest, Sha256};
use std::{
    io::{Read, Write},
    net::TcpStream,
};
pub const PORT: u16 = 47321;
const LIMIT: usize = 2048;
const PROLOGUE: &[u8] = b"DaTap LAN v1";
pub type Key = [u8; 32];
pub fn id(public: &Key) -> String {
    Sha256::digest(public)[..16]
        .iter()
        .map(|b| format!("{b:02x}"))
        .collect()
}
pub fn public(private: Key) -> Key {
    x25519_dalek::x25519(private, x25519_dalek::X25519_BASEPOINT_BYTES)
}
pub fn random() -> Result<Key, String> {
    let mut key = [0; 32];
    getrandom::fill(&mut key).map_err(err)?;
    Ok(key)
}
#[derive(Serialize, Deserialize, Debug, Clone, Copy, PartialEq)]
pub enum Input {
    Move(i32, i32),
    Button(u8, bool),
    Scroll(i32, i32),
    Key(u8, bool),
}
#[derive(Serialize, Deserialize, Debug, PartialEq)]
pub enum Msg {
    Commit(Key),
    Reveal(Key),
    Hello {
        name: String,
        mac: bool,
        trusted: bool,
        auto: bool,
        mode: Mode,
    },
    Confirm,
    Ready,
    Ping(u64),
    Pong(u64),
    Disconnect,
    Settings(Mode, bool),
    Layout(Side),
    Request(u64, Side, u16, bool),
    Accept(u64),
    Release(u64, u16),
    Frame(u64, u64, Input),
    State(u64, u64, [u8; 32], u8),
}
fn write(stream: &mut TcpStream, buf: &[u8]) -> Result<(), String> {
    let mut data = [0u8; LIMIT + 2];
    data[..2].copy_from_slice(&(buf.len() as u16).to_be_bytes());
    data[2..buf.len() + 2].copy_from_slice(buf);
    stream
        .write_all(&data[..buf.len() + 2])
        .map_err(transport_err)
}
fn read(stream: &mut TcpStream) -> Result<Vec<u8>, String> {
    let mut head = [0; 2];
    stream.read_exact(&mut head).map_err(transport_err)?;
    let n = u16::from_be_bytes(head) as usize;
    if !(16..=LIMIT).contains(&n) {
        return Err("无效帧长度或协议版本不匹配".into());
    }
    let mut data = vec![0; n];
    stream.read_exact(&mut data).map_err(transport_err)?;
    Ok(data)
}
pub(super) fn transport_err(e: std::io::Error) -> String {
    match e.kind() {
        std::io::ErrorKind::ConnectionRefused => {
            "连接被拒绝，请检查对方 DaTap 是否运行及防火墙设置".into()
        }
        std::io::ErrorKind::TimedOut => "连接或握手超时，请确认设备在同一局域网".into(),
        std::io::ErrorKind::WouldBlock => "连接暂不可读，请重试".into(),
        std::io::ErrorKind::ConnectionReset
        | std::io::ErrorKind::ConnectionAborted
        | std::io::ErrorKind::BrokenPipe
        | std::io::ErrorKind::UnexpectedEof => "连接中断或握手数据不完整".into(),
        _ => format!("网络连接失败：{e}"),
    }
}
pub struct Channel {
    pub stream: TcpStream,
    state: snow::TransportState,
    pub peer: Key,
    pub code: String,
    incoming: Vec<u8>,
}
impl Channel {
    pub fn send(&mut self, msg: &Msg) -> Result<(), String> {
        let data = postcard::to_stdvec(msg).map_err(err)?;
        let mut out = [0; LIMIT];
        let n = self.state.write_message(&data, &mut out).map_err(err)?;
        write(&mut self.stream, &out[..n])
    }
    pub fn recv(&mut self) -> Result<Msg, String> {
        let data = read(&mut self.stream)?;
        self.decode(&data)
    }
    // A partial frame must never block local release, even on a stalled TCP stream.
    pub fn poll(&mut self) -> Result<Option<Msg>, String> {
        let mut bytes = [0u8; LIMIT + 2];
        let complete = |buf: &[u8]| -> Result<Option<usize>, String> {
            if buf.len() < 2 {
                return Ok(None);
            }
            let n = u16::from_be_bytes([buf[0], buf[1]]) as usize;
            if !(16..=LIMIT).contains(&n) {
                return Err("无效帧长度".into());
            }
            Ok((buf.len() >= n + 2).then_some(n + 2))
        };
        if complete(&self.incoming)?.is_none() {
            match self.stream.read(&mut bytes) {
                Ok(0) => return Err("连接中断".into()),
                Ok(n) => self.incoming.extend_from_slice(&bytes[..n]),
                Err(e) if e.kind() == std::io::ErrorKind::WouldBlock => return Ok(None),
                Err(e) => return Err(err(e)),
            }
        }
        let Some(end) = complete(&self.incoming)? else {
            return Ok(None);
        };
        let frame = self.incoming[2..end].to_vec();
        self.incoming.drain(..end);
        self.decode(&frame).map(Some)
    }
    fn decode(&mut self, data: &[u8]) -> Result<Msg, String> {
        let mut out = [0; LIMIT];
        let n = self.state.read_message(data, &mut out).map_err(err)?;
        let (msg, extra) = postcard::take_from_bytes(&out[..n]).map_err(err)?;
        if !extra.is_empty() {
            return Err("消息包含多余字段".into());
        }
        Ok(msg)
    }
    pub fn connect(mut stream: TcpStream, private: &Key, initiator: bool) -> Result<Self, String> {
        // accept() on a nonblocking listener may yield a nonblocking stream on macOS.
        // Noise setup uses read_exact, so restore blocking mode before the handshake.
        stream.set_nonblocking(false).map_err(err)?;
        stream.set_nodelay(true).map_err(err)?;
        stream
            .set_read_timeout(Some(Duration::from_secs(2)))
            .map_err(err)?;
        stream
            .set_write_timeout(Some(Duration::from_millis(150)))
            .map_err(err)?;
        let builder = snow::Builder::new("Noise_XX_25519_ChaChaPoly_SHA256".parse().map_err(err)?)
            .prologue(PROLOGUE)
            .local_private_key(private);
        let mut hs = if initiator {
            builder.build_initiator()
        } else {
            builder.build_responder()
        }
        .map_err(err)?;
        let mut buf = [0; LIMIT];
        for sending in [initiator, !initiator, initiator] {
            if sending {
                let n = hs.write_message(&[], &mut buf).map_err(err)?;
                write(&mut stream, &buf[..n])?;
            } else if hs
                .read_message(&read(&mut stream)?, &mut buf)
                .map_err(err)?
                != 0
            {
                return Err("意外的握手载荷".into());
            }
        }
        let peer: Key = hs
            .get_remote_static()
            .ok_or("对端未提供身份")?
            .try_into()
            .map_err(err)?;
        if peer == public(*private) {
            return Err("不能连接本机".into());
        }
        let transcript = hs.get_handshake_hash().to_owned();
        let mut ch = Self {
            stream,
            state: hs.into_transport_mode().map_err(err)?,
            peer,
            code: String::new(),
            incoming: Vec::with_capacity(LIMIT + 2),
        };
        // Both parties commit before revealing. Bind each commitment to role and Noise transcript.
        let commit = |role: bool, nonce: Key| -> Key {
            Sha256::new()
                .chain_update(b"DaTap commit v1")
                .chain_update(&transcript)
                .chain_update([role as u8])
                .chain_update(nonce)
                .finalize()
                .into()
        };
        let nonce = random()?;
        ch.send(&Msg::Commit(commit(initiator, nonce)))?;
        let Msg::Commit(expected) = ch.recv()? else {
            return Err("配对承诺缺失".into());
        };
        ch.send(&Msg::Reveal(nonce))?;
        let Msg::Reveal(remote) = ch.recv()? else {
            return Err("配对随机数缺失".into());
        };
        if commit(!initiator, remote) != expected {
            return Err("配对承诺不匹配".into());
        }
        let (a, b) = if initiator {
            (nonce, remote)
        } else {
            (remote, nonce)
        };
        let digest = Sha256::new()
            .chain_update(b"DaTap SAS v1")
            .chain_update(transcript)
            .chain_update(a)
            .chain_update(b)
            .finalize();
        ch.code = format!(
            "{:06}",
            u64::from_be_bytes(digest[..8].try_into().unwrap()) % 1_000_000
        );
        Ok(ch)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::net::TcpListener;
    #[test]
    fn encrypted_pair() {
        let server = TcpListener::bind("127.0.0.1:0").unwrap();
        let addr = server.local_addr().unwrap();
        let join = std::thread::spawn(move || {
            let mut c = Channel::connect(server.accept().unwrap().0, &[1; 32], false).unwrap();
            assert_eq!(c.peer, public([2; 32]));
            assert_eq!(c.recv().unwrap(), Msg::Confirm);
            c.send(&Msg::Ready).unwrap();
            c.code
        });
        let mut c = Channel::connect(TcpStream::connect(addr).unwrap(), &[2; 32], true).unwrap();
        assert_eq!(c.peer, public([1; 32]));
        c.send(&Msg::Confirm).unwrap();
        assert_eq!(c.recv().unwrap(), Msg::Ready);
        assert_eq!(c.code.len(), 6);
        assert_eq!(c.code, join.join().unwrap());
    }

    #[test]
    fn accepted_nonblocking_stream_handles_delayed_handshake() {
        let server = TcpListener::bind("127.0.0.1:0").unwrap();
        let addr = server.local_addr().unwrap();
        let join = std::thread::spawn(move || {
            let (accepted, _) = server.accept().unwrap();
            accepted.set_nonblocking(true).unwrap();
            std::thread::sleep(Duration::from_millis(30));
            Channel::connect(accepted, &[1; 32], false).unwrap().peer
        });
        let stream = TcpStream::connect(addr).unwrap();
        let c = Channel::connect(stream, &[2; 32], true).unwrap();
        assert_eq!(c.peer, public([1; 32]));
        assert_eq!(join.join().unwrap(), public([2; 32]));
    }
}
