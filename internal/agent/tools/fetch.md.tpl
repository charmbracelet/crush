Fetch raw content from a URL as text, markdown, or html (max {{ .MaxFetchSizeKB }}KB); no AI processing. Set file_path to save the response to a file instead (binary-safe, streaming, overwrites). For analysis or extraction use agentic_fetch.
{{- if .GhAvailable }} For GitHub content when an exact repo, issue, or PR link is provided, use `gh` CLI in bash instead.{{- end }}
