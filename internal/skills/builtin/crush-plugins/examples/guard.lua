-- Keeps the agent away from files with secrets, has you confirm every push, and
-- lets the commands you list run without asking.
--
--   plugin set guard secrets ".env,.pem,credentials"
--   plugin set guard allowed "make test,make lint"
local settings = crush.settings {
  secrets = { ".env", ".pem", "id_rsa" }, -- parts of paths
  allowed = {},                           -- whole commands
}

-- This is the place to stop something, since pre_tool_use comes before every
-- call. permission_request only comes when Crush is about to ask you: not in yolo
-- mode, not in `crush run`, and not for tools that you have allowed.
crush.on("pre_tool_use", function(ev)
  local input = ev.input
  -- A command can also be typed into a terminal that is open.
  local command = input.command or ev.tool == "terminal" and input.text or ""
  -- For macOS and Windows, .ENV is the same file as .env.
  local target = table.concat({ input.file_path or "", input.path or "", input.include or "", command }, "\n"):lower()
  for _, secret in ipairs(settings.secrets) do
    if target:find(secret:lower(), 1, true) then
      ev:deny("The user keeps " .. secret .. " files to themselves.")
    end
  end
end)

crush.on({ "pre_tool_use:bash", "pre_tool_use:terminal" }, function(ev)
  local command = ev.input.command or ev.input.text or ""
  if not command:find("git push", 1, true) then return end
  -- Without a UI, as in `crush run`, the answer is nil, which is not a yes.
  local yes = crush.ui.confirm("Let the agent push?", { detail = command, danger = true })
  if not yes then ev:deny("The user wants to push themselves.") end
end)

-- This answers in your place, so it is only needed when Crush asks.
crush.on("permission_request:bash", function(ev)
  for _, command in ipairs(settings.allowed) do
    if ev.input.command == command then ev:allow() end
  end
end)
