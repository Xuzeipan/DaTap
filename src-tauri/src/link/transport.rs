use super::*;
use std::{
    io::{Read, Result, Write},
    net::TcpStream,
};

pub trait Wire: Read + Write + Send {
    fn prepare(&self) -> Result<()>;
    fn interactive(&self) -> Result<()>;
    fn bluetooth(&self) -> bool {
        false
    }
}
impl Wire for TcpStream {
    fn prepare(&self) -> Result<()> {
        self.set_nonblocking(false)?;
        self.set_nodelay(true)?;
        self.set_read_timeout(Some(Duration::from_secs(2)))?;
        self.set_write_timeout(Some(Duration::from_millis(150)))
    }
    fn interactive(&self) -> Result<()> {
        self.set_nonblocking(true)
    }
}
