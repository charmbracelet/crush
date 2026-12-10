use std::fmt;
use std::net::SocketAddr;
use std::path::{Component, Path, PathBuf};

/// Maximum length of a Unix socket path in bytes, mirroring the Go
/// server's portable `sun_path` bound.
const MAX_UNIX_SOCKET_PATH_LEN: usize = 104;

pub const USAGE: &str = "\
Usage: crush-supervisor [OPTIONS]

Options:
  --host HOST        Server host (unix:///path.sock, unix://@abstract,
                     tcp://127.0.0.1:8080, http://127.0.0.1:8080)
  -H HOST            Alias for --host
  --data-dir DIR     Data directory
  --explicit         Explicit server: refuse idle shutdown, keep
                     workspaces hosted after clients leave (Go's
                     `crush server` without CRUSH_SPAWNED_SERVER)
  --debug            Enable debug logging
  -h, --help         Show help
";

/// A parsed server host, mirroring the Go server's host URL handling.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Host {
    Unix(PathBuf),
    Abstract(String),
    Tcp(SocketAddr),
}

impl fmt::Display for Host {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Host::Unix(path) => write!(f, "unix://{}", path.display()),
            Host::Abstract(name) => write!(f, "unix://@{name}"),
            Host::Tcp(addr) => write!(f, "tcp://{addr}"),
        }
    }
}

/// Errors from host and flag parsing. Messages mirror the Go formats.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum CliError {
    InvalidFormat(String),
    InvalidTcpAddress(String),
    InvalidUnixSocketPath(String),
    UnsupportedScheme(String),
    MissingValue(String),
    UnknownFlag(String),
    UnexpectedArgument(String),
    InvalidValue { flag: String, value: String },
}

impl fmt::Display for CliError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            CliError::InvalidFormat(host) => write!(f, "invalid host format: {host}"),
            CliError::InvalidTcpAddress(addr) => write!(f, "invalid tcp address: {addr}"),
            CliError::InvalidUnixSocketPath(path) => {
                write!(f, "invalid unix socket path: {path}")
            }
            CliError::UnsupportedScheme(scheme) => {
                write!(f, "unsupported protocol scheme: {scheme}")
            }
            CliError::MissingValue(flag) => write!(f, "flag needs an argument: {flag}"),
            CliError::UnknownFlag(flag) => write!(f, "unknown flag: {flag}"),
            CliError::UnexpectedArgument(arg) => write!(f, "unexpected argument: {arg}"),
            CliError::InvalidValue { flag, value } => {
                write!(f, "invalid value {value:?} for flag {flag}")
            }
        }
    }
}

impl std::error::Error for CliError {}

/// Parses a host string into a [`Host`], mirroring `server.ParseHostURL`:
/// the `http` scheme aliases `tcp`, a relative unix socket path is made
/// absolute against the current directory, and a leading `@` names a
/// Linux abstract socket. A TCP base path is accepted and ignored, as
/// the Go server ignores it.
pub fn parse_host(input: &str) -> Result<Host, CliError> {
    let Some((proto, addr)) = input.split_once("://") else {
        return Err(CliError::InvalidFormat(input.to_string()));
    };
    match proto {
        "http" | "tcp" => {
            let host_part = addr.split('/').next().unwrap_or(addr);
            host_part
                .parse::<SocketAddr>()
                .map(Host::Tcp)
                .map_err(|_| CliError::InvalidTcpAddress(host_part.to_string()))
        }
        "unix" => {
            if addr.is_empty() {
                return Err(CliError::InvalidUnixSocketPath(addr.to_string()));
            }
            if let Some(name) = addr.strip_prefix('@') {
                if name.is_empty() {
                    return Err(CliError::InvalidUnixSocketPath(addr.to_string()));
                }
                return Ok(Host::Abstract(name.to_string()));
            }
            let path = Path::new(addr);
            if path.is_absolute() {
                Ok(Host::Unix(path.to_path_buf()))
            } else {
                let cwd = std::env::current_dir()
                    .map_err(|_| CliError::InvalidUnixSocketPath(addr.to_string()))?;
                Ok(Host::Unix(absolutize_unix(addr, &cwd)))
            }
        }
        other => Err(CliError::UnsupportedScheme(other.to_string())),
    }
}

/// Makes a relative unix socket path absolute against `cwd` and cleans
/// it lexically, mirroring Go's `filepath.Abs`.
fn absolutize_unix(addr: &str, cwd: &Path) -> PathBuf {
    clean_path(cwd.join(addr))
}

/// Lexically removes `.` components and resolves `..` components,
/// mirroring Go's `filepath.Clean` for absolute paths.
fn clean_path(path: PathBuf) -> PathBuf {
    let mut out = PathBuf::new();
    for comp in path.components() {
        match comp {
            Component::Prefix(p) => out.push(p.as_os_str()),
            Component::RootDir => out.push(Path::new("/")),
            Component::CurDir => {}
            Component::ParentDir => {
                let at_root = out.as_os_str() == "/" || out.as_os_str().is_empty();
                if !at_root {
                    out.pop();
                }
            }
            Component::Normal(c) => out.push(c),
        }
    }
    if out.as_os_str().is_empty() {
        out.push(".");
    }
    out
}

/// Returns the default host: a unix socket named `crush-<uid>.sock` in
/// the per-user runtime directory, falling back to `/tmp` when the
/// composed path would exceed the portable socket path limit.
pub fn default_host() -> String {
    let sock = format!("crush-{}.sock", current_uid());
    let dir = std::env::var_os("XDG_RUNTIME_DIR")
        .filter(|v| !v.is_empty())
        .map(PathBuf::from)
        .unwrap_or_else(std::env::temp_dir);
    let mut path = dir.join(&sock);
    if path.as_os_str().len() > MAX_UNIX_SOCKET_PATH_LEN {
        path = Path::new("/tmp").join(&sock);
    }
    format!("unix://{}", path.display())
}

fn current_uid() -> u32 {
    // SAFETY: getuid has no preconditions and cannot fail.
    unsafe { libc::getuid() }
}

/// Parsed command-line flags.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Args {
    pub host: String,
    pub data_dir: Option<PathBuf>,
    pub debug: bool,
    pub explicit: bool,
}

/// Outcome of parsing the command line.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum ParseOutcome {
    Run(Args),
    Help,
}

/// Parses `--host`/`-H`, `--data-dir`, and `--debug`, mirroring the Go
/// server command's flags.
pub fn parse_args(argv: &[String]) -> Result<ParseOutcome, CliError> {
    let mut host = default_host();
    let mut data_dir: Option<PathBuf> = None;
    let mut debug = false;
    // Explicit unless the caller marks this a spawned server, mirroring
    // Go: `crush server` disables idle shutdown and workspace
    // auto-close unless CRUSH_SPAWNED_SERVER is set.
    let mut explicit = spawned_server_env().is_none();
    let mut i = 0;
    while i < argv.len() {
        let arg = &argv[i];
        i += 1;
        if arg == "--" {
            if let Some(extra) = argv.get(i) {
                return Err(CliError::UnexpectedArgument(extra.clone()));
            }
            break;
        }
        if arg == "-h" || arg == "--help" {
            return Ok(ParseOutcome::Help);
        }
        if arg == "--explicit" {
            explicit = true;
            continue;
        }
        if let Some(value) = arg.strip_prefix("--explicit=") {
            explicit = parse_bool("--explicit", value)?;
            continue;
        }
        if arg == "--debug" {
            debug = true;
            continue;
        }
        if let Some(value) = arg.strip_prefix("--debug=") {
            debug = parse_bool("--debug", value)?;
            continue;
        }
        if arg == "--host" || arg == "-H" {
            host = take_value(argv, &mut i, arg)?;
            continue;
        }
        if let Some(value) = arg.strip_prefix("--host=") {
            host = value.to_string();
            continue;
        }
        if let Some(value) = arg.strip_prefix("-H")
            && !value.is_empty()
        {
            host = value.to_string();
            continue;
        }
        if arg == "--data-dir" {
            data_dir = Some(PathBuf::from(take_value(argv, &mut i, arg)?));
            continue;
        }
        if let Some(value) = arg.strip_prefix("--data-dir=") {
            data_dir = Some(PathBuf::from(value));
            continue;
        }
        if arg.starts_with('-') {
            return Err(CliError::UnknownFlag(arg.clone()));
        }
        return Err(CliError::UnexpectedArgument(arg.clone()));
    }
    Ok(ParseOutcome::Run(Args {
        host,
        data_dir,
        debug,
        explicit,
    }))
}

/// The spawned-server marker Go checks (`CRUSH_SPAWNED_SERVER`): a
/// client-spawned server keeps idle shutdown and auto-close; anything
/// else is explicit.
fn spawned_server_env() -> Option<String> {
    std::env::var("CRUSH_SPAWNED_SERVER")
        .ok()
        .filter(|v| !v.is_empty())
}

fn take_value(argv: &[String], i: &mut usize, flag: &str) -> Result<String, CliError> {
    let value = argv
        .get(*i)
        .ok_or_else(|| CliError::MissingValue(flag.to_string()))?;
    *i += 1;
    Ok(value.clone())
}

fn parse_bool(flag: &str, value: &str) -> Result<bool, CliError> {
    match value {
        "true" | "1" => Ok(true),
        "false" | "0" => Ok(false),
        _ => Err(CliError::InvalidValue {
            flag: flag.to_string(),
            value: value.to_string(),
        }),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parse_host_mirrors_go_cases() {
        assert_eq!(
            parse_host("tcp://127.0.0.1:8080").unwrap(),
            Host::Tcp("127.0.0.1:8080".parse().unwrap())
        );
        assert_eq!(
            parse_host("tcp://127.0.0.1:8080/api").unwrap(),
            Host::Tcp("127.0.0.1:8080".parse().unwrap())
        );
        assert_eq!(
            parse_host("http://127.0.0.1:8080").unwrap(),
            Host::Tcp("127.0.0.1:8080".parse().unwrap())
        );
        assert_eq!(
            parse_host("unix:///tmp/crush.sock").unwrap(),
            Host::Unix(PathBuf::from("/tmp/crush.sock"))
        );
        assert_eq!(
            parse_host("unix://@abstract").unwrap(),
            Host::Abstract("abstract".to_string())
        );
        assert!(matches!(
            parse_host("127.0.0.1:8080"),
            Err(CliError::InvalidFormat(_))
        ));
        assert!(matches!(
            parse_host("foo://bar"),
            Err(CliError::UnsupportedScheme(_))
        ));
        assert!(matches!(
            parse_host("tcp://not-an-address"),
            Err(CliError::InvalidTcpAddress(_))
        ));
    }

    #[test]
    fn relative_unix_path_is_made_absolute() {
        let cwd = Path::new("/wd");
        assert_eq!(
            absolutize_unix("sub/rel.sock", cwd),
            PathBuf::from("/wd/sub/rel.sock")
        );
        assert_eq!(
            absolutize_unix("./rel.sock", cwd),
            PathBuf::from("/wd/rel.sock")
        );
        assert_eq!(
            absolutize_unix("../rel.sock", cwd),
            PathBuf::from("/rel.sock")
        );
    }
}
