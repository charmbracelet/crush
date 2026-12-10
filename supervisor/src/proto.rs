use serde::{Deserialize, Serialize};

/// Control command that asks the server to shut down. The Rust
/// supervisor applies the same idleness rules to both spellings once
/// the workspace registry lands (Task 5); until then the plain
/// spelling is accepted and the idle spelling declines.
pub const COMMAND_SHUTDOWN: &str = "shutdown";

/// Control command that asks the server to shut down only when idle.
pub const COMMAND_SHUTDOWN_IF_IDLE: &str = "shutdown_if_idle";

/// Version information reported by `GET /v1/version`. Field names and
/// presence mirror the Go `proto.VersionInfo` exactly; Task 3 adds the
/// additive supervisor identity field.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct VersionInfo {
    pub version: String,
    pub commit: String,
    pub build_id: String,
    pub go_version: String,
    pub platform: String,
}

impl VersionInfo {
    /// The version information this build reports. `go_version` carries
    /// the Rust compiler version for wire compatibility; `platform`
    /// uses Go's GOOS/GOARCH spellings.
    pub fn current() -> Self {
        VersionInfo {
            version: env!("CARGO_PKG_VERSION").to_string(),
            commit: option_env!("CRUSH_COMMIT").unwrap_or_default().to_string(),
            build_id: option_env!("CRUSH_BUILD_ID")
                .unwrap_or_default()
                .to_string(),
            go_version: env!("RUSTC_VERSION").to_string(),
            platform: platform(),
        }
    }
}

fn platform() -> String {
    let arch = match std::env::consts::ARCH {
        "aarch64" => "arm64",
        "x86_64" => "amd64",
        other => other,
    };
    format!("{}/{arch}", std::env::consts::OS)
}

/// Error response body shared by every JSON error. Mirrors the Go
/// `proto.Error` shape.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Error {
    pub message: String,
}

/// Server control request accepted by `POST /v1/control`. Mirrors the
/// Go `proto.ServerControl` shape.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct ServerControl {
    #[serde(default)]
    pub command: String,
}
