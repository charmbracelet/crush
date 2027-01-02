Search the web via {{.Provider}}; returns titles, URLs, and snippets. Follow up with web_fetch to get full page content.
{{- if .Paid }} Each search is billed to the user, so make every query count.{{- end }}
{{- if .GhAvailable }} For GitHub searches when an exact repo name, issue, or link is provided, use `gh search` in bash instead.{{- end }}
