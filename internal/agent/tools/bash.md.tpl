Execute shell commands. A command still running after {{ .BackgroundAfter }} seconds moves to the background and returns a shell ID.

<usage>
- Runs in mvdan/sh, a Bash-compatible interpreter, on every platform including Windows. Use forward slashes in paths.
{{- if .Coreutils }}
- These coreutils are built in and behave the same on every platform and distro, including macOS and Windows:
  b2sum|base32|base64|basename|bc|cat|chgrp|chmod|chown|cksum|cmp|comm|compress|cp|csplit|cut|date|dd|diff|dirname|du|env|expand|expr|find|fmt|fold|grep|gunzip|gzcat|gzip|head|id|install|join|link|ln|logname|look|ls|md5sum|mkdir|mktemp|mv|nice|nl|nohup|nproc|numfmt|od|paste|patch|pr|printenv|readlink|realpath|rm|rmdir|sed|seq|sha1sum|sha224sum|sha256sum|sha384sum|sha512sum|shasum|shuf|sleep|sort|split|stat|strings|sum|sync|tac|tail|tar|tee|time|timeout|touch|tr|truncate|tsort|tty|uname|uncompress|unexpand|uniq|unlink|unzip|uudecode|uuencode|wc|which|whoami|xargs|yes|zcat|zip
{{- end }}
- Each command runs in a fresh shell; nothing persists between calls. Prefer absolute paths over `cd`.
- Use the grep, glob, view, and ls tools instead of `grep`, `find`, `cat`, `head`, `tail`, and `ls`.
{{- if .RgAvailable }}
- When you must search from the shell, use `rg`.
{{- end }}
- Chain commands with `;` or `&&`; avoid newlines outside quoted strings.
- Dangerous commands ({{ .BannedCommands }}) need explicit user approval.
- Output over {{ .MaxOutputLength }} characters is truncated; the marker names a file with the full output, which you can view.
- Use plain `sudo`, never `sudo -n`; the user can approve with Touch ID or another PAM method.
{{- if .Terminal }}
- Commands that need a terminal (password prompts, confirmations, full-screen TUIs) belong in the terminal tool.
{{- else }}
- Commands that need a terminal (password prompts, confirmations, full-screen TUIs) cannot run here; ask the user to run them.
{{- end }}
</usage>

<background_jobs>
- Run servers, watchers, and anything that never exits with run_in_background=true. Never append `&`.
- Builds, tests, git, and short scripts run in the foreground.
- A background job buys you time; keep working instead of calling job_output right away.
{{- if .JobReports}}
- When a background job finishes you get a `<job-report>` that starts a new turn. If the rest of your work needs its result, end your turn instead of waiting. Use job_output only for jobs that never report: ones still starting up (like a server), ones you killed, or ones that never exit.
{{- else}}
- Call job_output when the job's result is the next thing you need. wait=true blocks up to 2 minutes; use it only when waiting is the useful thing to do.
{{- end}}
- job_kill stops a job; job_list finds a job ID you lost.
</background_jobs>

<git_commits>
Only commit when the user asks. Then:
1. Run `git status`, `git diff`, and `git log -n 5` together to see the changes and the repo's message style.
2. Stage only relevant files. Never update git config, never use `-i`, never make empty commits, never push.
3. Write the message for a future reader who doesn't know the code: say why the change exists and what it enables, not which files or functions changed. First line under 72 characters, clear verb ("add" a capability, "update" an enhancement, "fix" a bug). Add a body only when the reasoning needs it.
4. Commit{{ if or (eq .Attribution.TrailerStyle "assisted-by") (eq .Attribution.TrailerStyle "co-authored-by")}} with attribution{{ end }} using a HEREDOC:
   git commit -m "$(cat <<'EOF'
Commit message here.
{{ if .Attribution.GeneratedWith }}

💘 Generated with Crush
{{- end}}
{{- if eq .Attribution.TrailerStyle "assisted-by" }}

Assisted-by: Crush:{{ .ModelID }}
{{- else if eq .Attribution.TrailerStyle "co-authored-by" }}

Co-Authored-By: Crush <crush@charm.land>
{{- end }}
EOF
)"
5. If a pre-commit hook fails, no commit was made: fix the problem, stage the fixes, and create a new commit. Never amend, because that rewrites the previous commit.
</git_commits>

<pull_requests>
Only open or update a PR when the user asks.{{ if .GhAvailable }} Use `gh` for all GitHub tasks.{{ end }}
1. Check `git status`, whether the branch tracks its remote, and `git log` plus `git diff main...HEAD` for every commit since main.
2. Branch, commit, and push with `-u` as needed.
3. Write a title and a 1-2 bullet body about why, covering all the changes, readable without the diff. Create it with a HEREDOC:
   gh pr create --title "title" --body "$(cat <<'EOF'
<summary>
{{- if .Attribution.GeneratedWith }}

💘 Generated with Crush
{{- end }}
EOF
)"
</pull_requests>
