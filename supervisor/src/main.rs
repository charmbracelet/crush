mod cli;
mod server;

use std::process::ExitCode;

#[tokio::main(flavor = "multi_thread")]
async fn main() -> ExitCode {
    let argv: Vec<String> = std::env::args().skip(1).collect();
    let args = match cli::parse_args(&argv) {
        Ok(cli::ParseOutcome::Help) => {
            print!("{}", cli::USAGE);
            return ExitCode::SUCCESS;
        }
        Ok(cli::ParseOutcome::Run(args)) => args,
        Err(e) => {
            eprintln!("crush-supervisor: {e}");
            eprintln!();
            eprint!("{}", cli::USAGE);
            return ExitCode::from(2);
        }
    };

    let host = match cli::parse_host(&args.host) {
        Ok(host) => host,
        Err(e) => {
            eprintln!("invalid server host: {e}");
            return ExitCode::FAILURE;
        }
    };

    if let Some(dir) = &args.data_dir
        && let Err(e) = std::fs::create_dir_all(dir)
    {
        eprintln!("failed to create data directory {}: {e}", dir.display());
        return ExitCode::FAILURE;
    }

    if args.debug {
        eprintln!("Debug logging enabled");
    }
    eprintln!("Starting Crush supervisor... addr={host}");

    // Server-level --data-dir only; workspace DBs resolve their
    // directory per workspace at create time, never from the
    // supervisor's cwd (`.crush` here would put every DB in the
    // cache server's directory).
    let data_dir = args.data_dir.clone().unwrap_or_default();
    let state = if args.explicit {
        eprintln!("Explicit server: idle shutdown disabled, workspaces stay hosted");
        server::AppState::explicit_for_host_with_data_dir(&host, data_dir)
    } else {
        server::AppState::for_host_with_data_dir(&host, data_dir)
    };
    match server::serve(host, state).await {
        Ok(()) => ExitCode::SUCCESS,
        Err(e) => {
            if e.kind() == std::io::ErrorKind::Interrupted {
                ExitCode::SUCCESS
            } else {
                eprintln!("Server error: {e}");
                ExitCode::FAILURE
            }
        }
    }
}
